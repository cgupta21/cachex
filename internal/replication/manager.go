package replication

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"cachex/internal/persistence"
	"cachex/internal/protocol"
	"cachex/internal/storage"
)

type queuedFrame struct {
	seq   uint64
	frame []byte
}

type replicaSub struct {
	id            string
	addr          string
	ch            chan queuedFrame
	state         atomic.Value // string
	offset        atomic.Uint64
	connectedUnix int64
	lastAckUnix   atomic.Int64
	overflow      atomic.Bool
}

// Manager coordinates primary-side replication streaming and replica-side
// synchronization as a server.Component.
type Manager struct {
	store   *storage.MemoryStore
	opts    Options
	logger  *slog.Logger
	runID   string
	backlog *Backlog

	subMu   sync.RWMutex
	subs    map[string]*replicaSub
	nextSub atomic.Uint64

	mu            sync.Mutex
	role          Role
	primaryAddr   string
	primaryRunID  string
	linkStatus    string
	syncState     SyncState
	syncProgress  int
	replOffset    uint64
	primaryOffset uint64
	fullSyncs     int64
	partialSyncs  int64
	reconnects    int64
	lastSyncUnix  int64
	lastError     string

	cancelReplica context.CancelFunc
	replicaWG     sync.WaitGroup
	started       bool
	onFullSync    func() error
}

// NewManager creates a replication Manager attached to store.
func NewManager(store *storage.MemoryStore, opts Options) *Manager {
	if store == nil {
		panic("replication.NewManager: store must not be nil")
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.Role == "" {
		opts.Role = RolePrimary
	}
	if opts.BacklogBytes <= 0 {
		opts.BacklogBytes = DefaultBacklogBytes
	}
	if opts.BacklogMaxEntries <= 0 {
		opts.BacklogMaxEntries = DefaultBacklogMaxEntries
	}
	if opts.ReconnectInterval <= 0 {
		opts.ReconnectInterval = DefaultReconnectInterval
	}
	if opts.HeartbeatInterval <= 0 {
		opts.HeartbeatInterval = DefaultHeartbeatInterval
	}
	if opts.MaxRecordBytes <= 0 {
		opts.MaxRecordBytes = DefaultMaxRecordBytes
	}
	if opts.MaxSnapshotBytes <= 0 {
		opts.MaxSnapshotBytes = DefaultMaxSnapshotBytes
	}

	m := &Manager{
		store:       store,
		opts:        opts,
		logger:      opts.Logger,
		runID:       generateRunID(),
		backlog:     NewBacklog(opts.BacklogBytes, opts.BacklogMaxEntries),
		subs:        make(map[string]*replicaSub),
		role:        opts.Role,
		primaryAddr: opts.PrimaryAddr,
		linkStatus:  "down",
		syncState:   SyncDisconnected,
	}
	return m
}

func generateRunID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// SetOnFullSync registers a callback invoked after a replica completes a full
// snapshot resynchronization so local persistence (snapshot/AOF) stays
// consistent with the restored primary state.
func (m *Manager) SetOnFullSync(fn func() error) {
	m.mu.Lock()
	m.onFullSync = fn
	m.mu.Unlock()
}

// Name implements server.Component.
func (m *Manager) Name() string {
	return "replication"
}

// RunID returns this node's unique replication run identifier.
func (m *Manager) RunID() string {
	return m.runID
}

// Role returns the current replication role (primary or replica).
func (m *Manager) Role() Role {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.role
}

// IsReplica reports whether this node is currently configured as a replica.
func (m *Manager) IsReplica() bool {
	return m.Role() == RoleReplica
}

// Start registers the replication mutation hook on the store and starts the
// background replica synchronization loop when configured as a replica.
func (m *Manager) Start(ctx context.Context) error {
	m.mu.Lock()
	m.started = true
	role := m.role
	addr := m.primaryAddr
	m.mu.Unlock()

	m.store.SetReplicationHook(m.PublishMutation)
	m.store.SetReplicaMode(role == RoleReplica)

	if role == RoleReplica && addr != "" {
		m.startReplicaLoop(addr)
	}
	_ = ctx
	return nil
}

// Stop disconnects replicas, stops any replica sync loop, and unregisters the
// store hook.
func (m *Manager) Stop(_ context.Context) error {
	m.store.SetReplicationHook(nil)
	m.stopReplicaLoop()

	m.subMu.Lock()
	for id, sub := range m.subs {
		close(sub.ch)
		delete(m.subs, id)
	}
	m.subMu.Unlock()
	return nil
}

// ReplicaOf dynamically switches this node between primary mode (addr == "")
// and replica mode (following addr).
func (m *Manager) ReplicaOf(addr string) error {
	addr = strings.TrimSpace(addr)
	m.stopReplicaLoop()

	m.mu.Lock()
	if addr == "" {
		m.role = RolePrimary
		m.primaryAddr = ""
		m.primaryRunID = ""
		m.linkStatus = "down"
		m.syncState = SyncDisconnected
		m.syncProgress = 0
		m.lastError = ""
		m.store.SetReplicaMode(false)
		m.mu.Unlock()
		m.logger.Info("replication switched to primary mode")
		return nil
	}

	if _, _, err := net.SplitHostPort(addr); err != nil {
		m.mu.Unlock()
		return fmt.Errorf("invalid primary address %q: %w", addr, err)
	}
	m.role = RoleReplica
	m.primaryAddr = addr
	m.primaryRunID = ""
	m.linkStatus = "down"
	m.syncState = SyncConnecting
	m.syncProgress = 0
	m.lastError = ""
	started := m.started
	m.store.SetReplicaMode(true)
	m.mu.Unlock()

	if started {
		m.startReplicaLoop(addr)
	}
	m.logger.Info("replication switched to replica mode", "primary", addr)
	return nil
}

func (m *Manager) startReplicaLoop(addr string) {
	m.stopReplicaLoop()
	ctx, cancel := context.WithCancel(context.Background())
	m.mu.Lock()
	m.cancelReplica = cancel
	m.mu.Unlock()

	m.replicaWG.Add(1)
	go func() {
		defer m.replicaWG.Done()
		m.runReplicaLoop(ctx, addr)
	}()
}

func (m *Manager) stopReplicaLoop() {
	m.mu.Lock()
	cancel := m.cancelReplica
	m.cancelReplica = nil
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	m.replicaWG.Wait()
}

// PublishMutation encodes a committed store mutation, appends it to the
// bounded replication backlog, and fans it out to connected replicas without
// blocking the store write lock.
func (m *Manager) PublishMutation(mut storage.Mutation) {
	frame, err := persistence.EncodeAOFRecord(mut, m.opts.MaxRecordBytes)
	if err != nil {
		m.logger.Error("replication encode failed", "seq", mut.Seq, "error", err)
		return
	}

	m.backlog.Append(mut.Seq, frame)

	qf := queuedFrame{seq: mut.Seq, frame: frame}
	m.subMu.RLock()
	for _, sub := range m.subs {
		select {
		case sub.ch <- qf:
		default:
			// Slow replica overflowed its in-flight queue; mark for disconnect
			// so it reconnects cleanly via backlog partial resync or full sync.
			sub.overflow.Store(true)
		}
	}
	m.subMu.RUnlock()
}

// HandleREPLSYNC serves an authenticated replica connection after the RESP2
// REPLSYNC command has been accepted. It runs synchronously until the replica
// disconnects or overflows its queue.
func (m *Manager) HandleREPLSYNC(conn net.Conn, reqRunID string, reqOffset uint64) error {
	if m.IsReplica() {
		_ = writeFrame(conn, frameError, []byte("node is currently a replica"))
		return errors.New("replsync rejected: node is a replica")
	}

	id := fmt.Sprintf("rep-%d", m.nextSub.Add(1))
	sub := &replicaSub{
		id:            id,
		addr:          conn.RemoteAddr().String(),
		ch:            make(chan queuedFrame, DefaultSubscriberQueue),
		connectedUnix: time.Now().Unix(),
	}
	sub.state.Store(string(SyncHandshake))
	sub.lastAckUnix.Store(time.Now().Unix())

	var (
		usePartial    bool
		partialFrames [][]byte
		snapBytes     []byte
		baseSeq       uint64
	)

	err := m.store.RunExclusive(func(snap storage.SnapshotData) (uint64, error) {
		baseSeq = snap.Sequence
		if reqRunID != "" && reqRunID == m.runID {
			if frames, ok := m.backlog.RangeSince(reqOffset); ok {
				usePartial = true
				partialFrames = frames
				sub.offset.Store(reqOffset)
				m.subMu.Lock()
				m.subs[id] = sub
				m.subMu.Unlock()
				return snap.Sequence, nil
			}
		}

		encoded, err := persistence.EncodeSnapshotBytes(snap, m.opts.MaxRecordBytes)
		if err != nil {
			return 0, err
		}
		snapBytes = encoded
		sub.offset.Store(snap.Sequence)
		m.subMu.Lock()
		m.subs[id] = sub
		m.subMu.Unlock()
		return snap.Sequence, nil
	})
	if err != nil {
		_ = writeFrame(conn, frameError, []byte(err.Error()))
		return err
	}

	defer func() {
		m.subMu.Lock()
		delete(m.subs, id)
		m.subMu.Unlock()
	}()

	// Clear any short RESP2 command deadlines for the long-lived stream.
	_ = conn.SetDeadline(time.Time{})

	if usePartial {
		sub.state.Store(string(SyncPartial))
		payload := make([]byte, len(m.runID)+8)
		copy(payload[:len(m.runID)], m.runID)
		binary.LittleEndian.PutUint64(payload[len(m.runID):], reqOffset)
		if err := writeFrame(conn, framePartialSync, payload); err != nil {
			return err
		}
		for _, f := range partialFrames {
			if err := writeFrame(conn, frameMutation, f); err != nil {
				return err
			}
		}
		baseSeq = reqOffset
	} else {
		sub.state.Store(string(SyncFull))
		startPayload := make([]byte, len(m.runID)+16)
		copy(startPayload[:len(m.runID)], m.runID)
		binary.LittleEndian.PutUint64(startPayload[len(m.runID):], baseSeq)
		binary.LittleEndian.PutUint64(startPayload[len(m.runID)+8:], uint64(len(snapBytes)))
		if err := writeFrame(conn, frameFullSyncStart, startPayload); err != nil {
			return err
		}
		for off := 0; off < len(snapBytes); off += maxChunkSize {
			end := off + maxChunkSize
			if end > len(snapBytes) {
				end = len(snapBytes)
			}
			if err := writeFrame(conn, frameFullSyncChunk, snapBytes[off:end]); err != nil {
				return err
			}
		}
		if err := writeFrame(conn, frameFullSyncEnd, nil); err != nil {
			return err
		}
	}

	sub.state.Store(string(SyncStreaming))
	m.logger.Info("replica synchronized", "replica_id", id, "addr", sub.addr, "partial", usePartial, "base_seq", baseSeq)

	// Read ACK frames asynchronously from the replica.
	ackDone := make(chan struct{})
	go func() {
		defer close(ackDone)
		for {
			t, payload, rerr := readFrame(conn, 1024)
			if rerr != nil {
				return
			}
			if t == frameAck && len(payload) == 8 {
				off := binary.LittleEndian.Uint64(payload)
				sub.offset.Store(off)
				sub.lastAckUnix.Store(time.Now().Unix())
			}
		}
	}()

	ticker := time.NewTicker(m.opts.HeartbeatInterval)
	defer ticker.Stop()

	lastSent := baseSeq
	for {
		if sub.overflow.Load() {
			return errors.New("replica output buffer overflow")
		}
		select {
		case <-ackDone:
			return nil
		case qf, ok := <-sub.ch:
			if !ok {
				return nil
			}
			if qf.seq <= lastSent {
				continue
			}
			if err := writeFrame(conn, frameMutation, qf.frame); err != nil {
				return err
			}
			lastSent = qf.seq
		case <-ticker.C:
			var pingPayload [8]byte
			binary.LittleEndian.PutUint64(pingPayload[:], m.store.MutationSeq())
			if err := writeFrame(conn, framePing, pingPayload[:]); err != nil {
				return err
			}
		}
	}
}

func (m *Manager) runReplicaLoop(ctx context.Context, addr string) {
	first := true
	for {
		if ctx.Err() != nil {
			return
		}
		if !first {
			m.mu.Lock()
			m.reconnects++
			m.mu.Unlock()
		}
		first = false

		err := m.syncOnce(ctx, addr)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			m.mu.Lock()
			m.linkStatus = "down"
			m.syncState = SyncDisconnected
			m.lastError = err.Error()
			m.mu.Unlock()
			m.logger.Warn("replication link dropped", "primary", addr, "error", err)
		}

		timer := time.NewTimer(m.opts.ReconnectInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func (m *Manager) dialPrimary(ctx context.Context, addr string) (net.Conn, error) {
	d := net.Dialer{Timeout: 5 * time.Second}
	if m.opts.TLSEnabled || m.opts.TLSConfig != nil {
		tlsCfg := m.opts.TLSConfig
		if tlsCfg == nil {
			tlsCfg = &tls.Config{MinVersion: tls.VersionTLS12}
		}
		dialer := tls.Dialer{NetDialer: &d, Config: tlsCfg}
		return dialer.DialContext(ctx, "tcp", addr)
	}
	return d.DialContext(ctx, "tcp", addr)
}

func (m *Manager) syncOnce(ctx context.Context, addr string) error {
	m.mu.Lock()
	m.syncState = SyncConnecting
	m.linkStatus = "down"
	reqRunID := m.primaryRunID
	reqOffset := m.replOffset
	m.mu.Unlock()

	conn, err := m.dialPrimary(ctx, addr)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()

	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.Close()
		case <-done:
		}
	}()

	reader := protocol.NewReader(bufio.NewReader(conn), protocol.Limits{
		MaxRequestBytes:  1 << 20,
		MaxBulkBytes:     512 << 10,
		MaxArrayElements: 64,
		MaxNestingDepth:  4,
	})
	writer := protocol.NewWriter(conn)

	// Authenticate if credentials are configured.
	if m.opts.AuthPassword != "" {
		var authCmd []protocol.Value
		if m.opts.AuthUsername != "" {
			authCmd = []protocol.Value{
				protocol.BulkString([]byte("AUTH")),
				protocol.BulkString([]byte(m.opts.AuthUsername)),
				protocol.BulkString([]byte(m.opts.AuthPassword)),
			}
		} else {
			authCmd = []protocol.Value{
				protocol.BulkString([]byte("AUTH")),
				protocol.BulkString([]byte(m.opts.AuthPassword)),
			}
		}
		if err := writer.WriteValue(protocol.Array(authCmd)); err != nil {
			return fmt.Errorf("send AUTH: %w", err)
		}
		if err := writer.Flush(); err != nil {
			return fmt.Errorf("flush AUTH: %w", err)
		}
		resp, err := reader.ReadValue()
		if err != nil {
			return fmt.Errorf("read AUTH response: %w", err)
		}
		if resp.Type == protocol.TypeError {
			return fmt.Errorf("AUTH failed: %s", resp.Str)
		}
	}

	m.mu.Lock()
	m.syncState = SyncHandshake
	m.mu.Unlock()

	syncCmd := protocol.Array([]protocol.Value{
		protocol.BulkString([]byte("REPLSYNC")),
		protocol.BulkString([]byte(reqRunID)),
		protocol.BulkString([]byte(strconv.FormatUint(reqOffset, 10))),
	})
	if err := writer.WriteValue(syncCmd); err != nil {
		return fmt.Errorf("send REPLSYNC: %w", err)
	}
	if err := writer.Flush(); err != nil {
		return fmt.Errorf("flush REPLSYNC: %w", err)
	}

	// Consume replication frames from the hijacked TCP/TLS stream.
	var (
		snapBuf      []byte
		snapExpected uint64
		snapSeq      uint64
		snapRunID    string
	)
	maxFrame := m.opts.MaxRecordBytes + 64
	if maxChunkSize+64 > maxFrame {
		maxFrame = maxChunkSize + 64
	}

	for {
		t, payload, err := readFrame(conn, maxFrame)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return errors.New("primary closed replication stream")
			}
			return err
		}

		switch t {
		case frameError:
			return fmt.Errorf("primary error: %s", string(payload))

		case frameFullSyncStart:
			if len(payload) < 48 {
				return errors.New("invalid full sync start frame")
			}
			snapRunID = string(payload[:32])
			snapSeq = binary.LittleEndian.Uint64(payload[32:40])
			snapExpected = binary.LittleEndian.Uint64(payload[40:48])
			if snapExpected > uint64(m.opts.MaxSnapshotBytes) {
				return fmt.Errorf("snapshot size %d exceeds limit %d", snapExpected, m.opts.MaxSnapshotBytes)
			}
			snapBuf = make([]byte, 0, snapExpected)
			m.mu.Lock()
			m.syncState = SyncFull
			m.syncProgress = 0
			m.mu.Unlock()

		case frameFullSyncChunk:
			if uint64(len(snapBuf)+len(payload)) > uint64(m.opts.MaxSnapshotBytes) {
				return errors.New("snapshot chunk exceeded limit")
			}
			snapBuf = append(snapBuf, payload...)
			if snapExpected > 0 {
				pct := int((uint64(len(snapBuf)) * 100) / snapExpected)
				if pct > 99 {
					pct = 99
				}
				m.mu.Lock()
				m.syncProgress = pct
				m.mu.Unlock()
			}

		case frameFullSyncEnd:
			snap, err := persistence.LoadSnapshotBytes(snapBuf, m.opts.MaxRecordBytes)
			if err != nil {
				return fmt.Errorf("decode full sync snapshot: %w", err)
			}
			m.store.ForceRestoreSnapshot(snap)
			snapBuf = nil
			m.mu.Lock()
			cb := m.onFullSync
			m.mu.Unlock()
			if cb != nil {
				if cerr := cb(); cerr != nil {
					return fmt.Errorf("persist full sync snapshot: %w", cerr)
				}
			}
			m.mu.Lock()
			m.primaryRunID = snapRunID
			m.replOffset = snapSeq
			m.primaryOffset = snapSeq
			m.linkStatus = "up"
			m.syncState = SyncStreaming
			m.syncProgress = 100
			m.fullSyncs++
			m.lastSyncUnix = time.Now().Unix()
			m.lastError = ""
			m.mu.Unlock()
			m.sendAck(conn, snapSeq)

		case framePartialSync:
			if len(payload) < 40 {
				return errors.New("invalid partial sync frame")
			}
			runID := string(payload[:32])
			fromSeq := binary.LittleEndian.Uint64(payload[32:40])
			m.mu.Lock()
			m.primaryRunID = runID
			if fromSeq > m.primaryOffset {
				m.primaryOffset = fromSeq
			}
			m.linkStatus = "up"
			m.syncState = SyncStreaming
			m.syncProgress = 100
			m.partialSyncs++
			m.lastSyncUnix = time.Now().Unix()
			m.lastError = ""
			m.mu.Unlock()

		case frameMutation:
			mut, err := persistence.DecodeAOFRecord(payload, m.opts.MaxRecordBytes)
			if err != nil {
				return fmt.Errorf("decode replicated mutation: %w", err)
			}
			m.mu.Lock()
			cur := m.replOffset
			m.mu.Unlock()
			if mut.Seq <= cur {
				continue
			}
			m.store.ApplyReplayMutation(mut)
			m.mu.Lock()
			m.replOffset = mut.Seq
			if mut.Seq > m.primaryOffset {
				m.primaryOffset = mut.Seq
			}
			m.linkStatus = "up"
			m.syncState = SyncStreaming
			m.lastSyncUnix = time.Now().Unix()
			m.mu.Unlock()
			m.sendAck(conn, mut.Seq)

		case framePing:
			if len(payload) == 8 {
				pOff := binary.LittleEndian.Uint64(payload)
				m.mu.Lock()
				if pOff > m.primaryOffset {
					m.primaryOffset = pOff
				}
				cur := m.replOffset
				m.mu.Unlock()
				m.sendAck(conn, cur)
			}
		}
	}
}

func (m *Manager) sendAck(conn net.Conn, off uint64) {
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], off)
	_ = writeFrame(conn, frameAck, b[:])
}

// Status returns a snapshot of replication topology, offsets, backlog, lag,
// and connected replica health.
func (m *Manager) Status() Status {
	first, size, used, maxB, _ := m.backlog.Stats()
	storeSeq := m.store.MutationSeq()

	m.mu.Lock()
	st := Status{
		Role:               string(m.role),
		RunID:              m.runID,
		MasterReplOffset:   storeSeq,
		BacklogFirstOffset: first,
		BacklogSize:        size,
		BacklogBytes:       used,
		BacklogMaxBytes:    maxB,
		PrimaryAddr:        m.primaryAddr,
		PrimaryRunID:       m.primaryRunID,
		LinkStatus:         m.linkStatus,
		SyncState:          string(m.syncState),
		SyncProgress:       m.syncProgress,
		ReplOffset:         m.replOffset,
		PrimaryOffset:      m.primaryOffset,
		FullSyncs:          m.fullSyncs,
		PartialSyncs:       m.partialSyncs,
		Reconnects:         m.reconnects,
		LastSyncUnix:       m.lastSyncUnix,
		LastError:          m.lastError,
	}
	m.mu.Unlock()

	if st.PrimaryOffset > st.ReplOffset {
		st.Lag = st.PrimaryOffset - st.ReplOffset
	}

	m.subMu.RLock()
	st.ConnectedReplicas = make([]ReplicaInfo, 0, len(m.subs))
	for _, sub := range m.subs {
		off := sub.offset.Load()
		var lag uint64
		if storeSeq > off {
			lag = storeSeq - off
		}
		state, _ := sub.state.Load().(string)
		st.ConnectedReplicas = append(st.ConnectedReplicas, ReplicaInfo{
			ID:            sub.id,
			Addr:          sub.addr,
			State:         state,
			Offset:        off,
			Lag:           lag,
			ConnectedUnix: sub.connectedUnix,
			LastAckUnix:   sub.lastAckUnix.Load(),
		})
	}
	m.subMu.RUnlock()

	return st
}
