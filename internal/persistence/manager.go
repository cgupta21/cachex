package persistence

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"cachex/internal/storage"
)

const (
	SnapshotFileName = "cachex.snap"
	AOFFileName      = "cachex.aof"
)

// Options configures a persistence Manager.
type Options struct {
	DataDir          string
	AOFEnabled       bool
	AOFFsync         FsyncPolicy
	SnapshotEnabled  bool
	SnapshotInterval time.Duration
	MaxRecordBytes   int
	Logger           *slog.Logger
}

// Manager coordinates crash recovery, AOF logging, manual/automatic snapshots,
// and graceful shutdown integration as a server.Component.
type Manager struct {
	store         *storage.MemoryStore
	opts          Options
	logger        *slog.Logger
	aofPath       string
	snapPath      string
	aof           *AOFWriter
	lastSaveUnix  atomic.Int64
	bgsaveRunning atomic.Bool
	lastAppendErr atomic.Pointer[error]
	mu            sync.Mutex
	stopCh        chan struct{}
	wg            sync.WaitGroup
	bgsaveWG      sync.WaitGroup
	started       bool
}

// NewManager creates a persistence Manager bound to store.
func NewManager(store *storage.MemoryStore, opts Options) *Manager {
	if store == nil {
		panic("persistence.NewManager: store must not be nil")
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.MaxRecordBytes <= 0 {
		opts.MaxRecordBytes = DefaultMaxRecordBytes
	}
	if opts.AOFFsync == "" {
		opts.AOFFsync = FsyncEverySec
	}

	var snapPath, aofPath string
	if opts.DataDir != "" {
		snapPath = filepath.Join(opts.DataDir, SnapshotFileName)
		aofPath = filepath.Join(opts.DataDir, AOFFileName)
	}

	return &Manager{
		store:    store,
		opts:     opts,
		logger:   opts.Logger,
		snapPath: snapPath,
		aofPath:  aofPath,
	}
}

// Name implements server.Component.
func (m *Manager) Name() string {
	return "persistence"
}

// Enabled reports whether either AOF or snapshotting is enabled.
func (m *Manager) Enabled() bool {
	return m.opts.DataDir != "" && (m.opts.AOFEnabled || m.opts.SnapshotEnabled)
}

// LastSave returns the Unix timestamp (seconds) of the last successful snapshot.
func (m *Manager) LastSave() int64 {
	return m.lastSaveUnix.Load()
}

// LastError returns the most recent asynchronous AOF write error, if any.
func (m *Manager) LastError() error {
	ptr := m.lastAppendErr.Load()
	if ptr == nil {
		return nil
	}
	return *ptr
}

// Recover restores the latest snapshot (if present) and replays any AOF
// records with sequence numbers strictly greater than the snapshot sequence.
func (m *Manager) Recover() error {
	if !m.Enabled() {
		return nil
	}
	if err := os.MkdirAll(m.opts.DataDir, 0o755); err != nil {
		return fmt.Errorf("create data dir: %w", err)
	}

	var snapSeq uint64
	if m.snapPath != "" {
		if _, err := os.Stat(m.snapPath); err == nil {
			snap, err := LoadSnapshot(m.snapPath, m.opts.MaxRecordBytes)
			if err != nil {
				return fmt.Errorf("load snapshot %q: %w", m.snapPath, err)
			}
			snapSeq = snap.Sequence
			restored := m.store.RestoreSnapshot(snap)
			m.logger.Info("restored snapshot", "path", m.snapPath, "sequence", snapSeq, "keys", restored)
			if info, err := os.Stat(m.snapPath); err == nil {
				m.lastSaveUnix.Store(info.ModTime().Unix())
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}

	if m.opts.AOFEnabled && m.aofPath != "" {
		if _, err := os.Stat(m.aofPath); err == nil {
			res, err := ReplayAOF(m.aofPath, m.opts.MaxRecordBytes, true)
			if err != nil {
				return fmt.Errorf("replay AOF %q: %w", m.aofPath, err)
			}
			applied := 0
			for _, mut := range res.Records {
				if mut.Seq <= snapSeq {
					continue
				}
				if m.store.ApplyReplayMutation(mut) {
					applied++
				}
			}
			m.logger.Info(
				"replayed AOF",
				"path", m.aofPath,
				"total_records", len(res.Records),
				"applied", applied,
				"truncated_tail", res.Truncated,
			)
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}

	return nil
}

// Start performs recovery, opens the AOF writer (if enabled), hooks committed
// store mutations, and starts automatic snapshots (if configured).
func (m *Manager) Start(_ context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.started || !m.Enabled() {
		return nil
	}

	if err := m.Recover(); err != nil {
		return err
	}

	if m.opts.AOFEnabled {
		w, err := OpenAOFWriter(m.aofPath, m.opts.AOFFsync, m.opts.MaxRecordBytes)
		if err != nil {
			return fmt.Errorf("open AOF %q: %w", m.aofPath, err)
		}
		m.aof = w
		m.store.SetMutationHook(func(mut storage.Mutation) {
			if err := m.aof.Append(mut); err != nil {
				e := err
				m.lastAppendErr.Store(&e)
				m.logger.Error("AOF append failed", "seq", mut.Seq, "error", err)
			}
		})
	}

	if m.opts.SnapshotEnabled && m.opts.SnapshotInterval > 0 {
		m.stopCh = make(chan struct{})
		m.wg.Add(1)
		go m.autoSnapshotLoop(m.stopCh)
	}

	m.started = true
	m.logger.Info(
		"persistence manager started",
		"data_dir", m.opts.DataDir,
		"aof_enabled", m.opts.AOFEnabled,
		"aof_fsync", string(m.opts.AOFFsync),
		"snapshot_enabled", m.opts.SnapshotEnabled,
	)
	return nil
}

// Stop stops background snapshots, waits for any in-flight BGSAVE, clears the
// mutation hook, syncs and closes the AOF writer.
func (m *Manager) Stop(ctx context.Context) error {
	m.mu.Lock()
	if !m.started {
		m.mu.Unlock()
		return nil
	}
	m.started = false
	stopCh := m.stopCh
	m.store.SetMutationHook(nil)
	aof := m.aof
	m.aof = nil
	m.mu.Unlock()

	if stopCh != nil {
		close(stopCh)
	}

	done := make(chan struct{})
	go func() {
		m.wg.Wait()
		m.bgsaveWG.Wait()
		close(done)
	}()

	var errs []error
	select {
	case <-done:
	case <-ctx.Done():
		errs = append(errs, ctx.Err())
	}

	if aof != nil {
		if err := aof.Close(); err != nil {
			errs = append(errs, err)
		}
	}

	m.logger.Info("persistence manager stopped cleanly")
	return errors.Join(errs...)
}

// Save captures a consistent snapshot and atomically writes it to disk.
func (m *Manager) Save() error {
	if m.snapPath == "" {
		return errors.New("persistence data_dir is not configured")
	}
	snap := m.store.ExportSnapshot()
	if err := SaveSnapshot(m.snapPath, snap, m.opts.MaxRecordBytes); err != nil {
		return err
	}
	m.lastSaveUnix.Store(m.store.Now().Unix())
	return nil
}

// BGSave starts Save in a background goroutine if one is not already running.
func (m *Manager) BGSave() error {
	if m.snapPath == "" {
		return errors.New("persistence data_dir is not configured")
	}
	if !m.bgsaveRunning.CompareAndSwap(false, true) {
		return ErrSaveInProgress
	}

	m.bgsaveWG.Add(1)
	go func() {
		defer m.bgsaveWG.Done()
		defer m.bgsaveRunning.Store(false)
		if err := m.Save(); err != nil {
			m.logger.Error("background snapshot failed", "error", err)
			return
		}
		m.logger.Info("background snapshot completed", "path", m.snapPath)
	}()
	return nil
}

// CompactAOF runs atomically under the store's exclusive write lock so sequence
// numbers remain strictly unique/monotonic and no acknowledged concurrent write
// can fall into a compaction rename crash-loss window.
func (m *Manager) CompactAOF() error {
	m.mu.Lock()
	aof := m.aof
	m.mu.Unlock()
	if aof == nil {
		return errors.New("AOF is not enabled")
	}

	return m.store.RunExclusive(func(snap storage.SnapshotData) (uint64, error) {
		if m.snapPath != "" && m.opts.SnapshotEnabled {
			if err := SaveSnapshot(m.snapPath, snap, m.opts.MaxRecordBytes); err != nil {
				e := err
				m.lastAppendErr.Store(&e)
				return snap.Sequence, err
			}
			m.lastSaveUnix.Store(m.store.Now().Unix())
			if err := aof.Compact(storage.SnapshotData{Sequence: snap.Sequence}); err != nil {
				e := err
				m.lastAppendErr.Store(&e)
				return snap.Sequence, err
			}
			return snap.Sequence, nil
		}

		lastSeq, err := aof.CompactWithSeq(snap)
		if err != nil {
			e := err
			m.lastAppendErr.Store(&e)
			return snap.Sequence, err
		}
		return lastSeq, nil
	})
}

func (m *Manager) autoSnapshotLoop(stopCh <-chan struct{}) {
	defer m.wg.Done()
	ticker := time.NewTicker(m.opts.SnapshotInterval)
	defer ticker.Stop()

	for {
		select {
		case <-stopCh:
			return
		case <-ticker.C:
			if err := m.BGSave(); err != nil && !errors.Is(err, ErrSaveInProgress) {
				m.logger.Error("auto snapshot trigger failed", "error", err)
			}
		}
	}
}
