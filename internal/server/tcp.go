package server

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"cachex/internal/config"
	"cachex/internal/engine"
	"cachex/internal/metrics"
	"cachex/internal/protocol"
	"cachex/internal/pubsub"
	"cachex/internal/replication"
	"cachex/internal/security"
	"cachex/internal/storage"
)

// ErrNonLoopbackHost is returned when the TCP server is configured to bind to
// a non-loopback address while authentication is not implemented.
var ErrNonLoopbackHost = errors.New("TCP listener is restricted to loopback interfaces until authentication is implemented")

// TCPServer serves RESP2 commands over TCP using an engine.Executor and
// integrates with Lifecycle as a Component.
type TCPServer struct {
	cfg           config.Config
	logger        *slog.Logger
	executor      engine.Executor
	limits        protocol.Limits
	writeGuard    func() error
	lastSaveFn    func() int64
	store         *storage.MemoryStore
	broker        *pubsub.Broker
	auth          *security.AuthManager
	tlsCfg        *tls.Config
	repl          *replication.Manager
	txMu          sync.RWMutex
	maxTxQueue    int
	maxTxBytes    int
	maxRespBytes  int
	maxSubs       int
	nextConnID    atomic.Uint64
	startedAt     time.Time
	totalCommands atomic.Int64
	rateLimited   atomic.Int64
	pubsubClients atomic.Int64
	pubsubDropped atomic.Int64
	latency       *metrics.LatencyTracker

	mu       sync.Mutex
	listener net.Listener
	conns    map[net.Conn]struct{}
	stopping atomic.Bool
	connSem  chan struct{}
	wg       sync.WaitGroup
}

// NewTCPServer constructs a TCPServer backed by executor.
func NewTCPServer(cfg config.Config, logger *slog.Logger, executor engine.Executor) *TCPServer {
	if logger == nil {
		logger = slog.Default()
	}
	if executor == nil {
		panic("server.NewTCPServer: executor must not be nil")
	}

	limits := protocol.Limits{
		MaxRequestBytes:  cfg.MaxRequestBytes,
		MaxBulkBytes:     cfg.MaxBulkBytes,
		MaxArrayElements: cfg.MaxArrayElements,
		MaxNestingDepth:  cfg.MaxNestingDepth,
	}

	maxTxBytes := cfg.MaxTxQueueBytes
	if maxTxBytes <= 0 {
		maxTxBytes = config.DefaultMaxTxQueueBytes
	}
	maxRespBytes := cfg.MaxResponseBytes
	if maxRespBytes <= 0 {
		maxRespBytes = config.DefaultMaxResponseBytes
	}
	maxSubs := cfg.MaxSubscriptions
	if maxSubs <= 0 {
		maxSubs = config.DefaultMaxSubscriptions
	}

	s := &TCPServer{
		cfg:          cfg,
		logger:       logger,
		executor:     executor,
		limits:       limits,
		broker:       pubsub.NewBroker(pubsub.DefaultQueueSize),
		maxTxQueue:   DefaultMaxTxQueueLen,
		maxTxBytes:   maxTxBytes,
		maxRespBytes: maxRespBytes,
		maxSubs:      maxSubs,
		startedAt:    time.Now(),
		latency:      metrics.NewLatencyTracker(),
		conns:        make(map[net.Conn]struct{}),
		connSem:      make(chan struct{}, cfg.MaxConnections),
	}
	s.store = s.extractMemoryStore()
	return s
}

// SetAuth configures role-based authentication and authorization on the server.
func (s *TCPServer) SetAuth(auth *security.AuthManager) {
	s.auth = auth
}

// SetTLSConfig enables TLS on the TCP listener using tlsCfg.
func (s *TCPServer) SetTLSConfig(tlsCfg *tls.Config) {
	s.tlsCfg = tlsCfg
}

// SetReplication attaches the replication Manager for REPLSYNC, REPLICAOF,
// ROLE, INFO Replication, and read-only replica enforcement.
func (s *TCPServer) SetReplication(r *replication.Manager) {
	s.repl = r
}

// SetLastSaveFunc registers a callback for INFO Persistence last_save_time.
func (s *TCPServer) SetLastSaveFunc(fn func() int64) {
	s.mu.Lock()
	s.lastSaveFn = fn
	s.mu.Unlock()
}

// ExecuteShared runs a command under the same transaction read lock and
// durability guard used by TCP clients so HTTP management commands share
// isolation and durability semantics with TCP connections.
func (s *TCPServer) ExecuteShared(name string, args [][]byte) (engine.Result, error) {
	s.mu.Lock()
	guard := s.writeGuard
	s.mu.Unlock()

	s.txMu.RLock()
	defer s.txMu.RUnlock()

	readOnly := isReadOnlyCommand(name)
	if !readOnly && s.repl != nil && s.repl.IsReplica() {
		return engine.Result{}, errors.New("READONLY You can't write against a read only replica.")
	}
	if guard != nil && !readOnly {
		if derr := guard(); derr != nil {
			return engine.Result{}, fmt.Errorf("persistence error: %w", derr)
		}
	}
	s.totalCommands.Add(1)
	res, err := s.executor.Execute(name, args)
	if err == nil && guard != nil && !readOnly {
		if derr := guard(); derr != nil {
			return engine.Result{}, fmt.Errorf("persistence error: %w", derr)
		}
	}
	return res, err
}

// Broker returns the server's Pub/Sub broker (useful for tests/diagnostics).
func (s *TCPServer) Broker() *pubsub.Broker {
	return s.broker
}

// SetDurabilityCheck registers a callback invoked after command execution so
// AOF append/fsync failures surface to the client instead of silently returning
// OK.
func (s *TCPServer) SetDurabilityCheck(fn func() error) {
	s.mu.Lock()
	s.writeGuard = fn
	s.mu.Unlock()
}

// LatencySnapshot returns measured command execution latency percentiles.
func (s *TCPServer) LatencySnapshot() metrics.LatencySnapshot {
	return s.latency.Snapshot()
}

// Name implements Component.
func (s *TCPServer) Name() string {
	return "tcp-server"
}

// Addr returns the bound listener address, or empty string when not started.
func (s *TCPServer) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.listener == nil {
		return ""
	}
	return s.listener.Addr().String()
}

// ActiveConnections returns the number of currently tracked client connections.
func (s *TCPServer) ActiveConnections() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.conns)
}

// Start verifies the configured host is loopback (unless both AUTH and TLS are
// enabled), binds the TCP/TLS listener, and starts accepting clients.
func (s *TCPServer) Start(_ context.Context) error {
	if err := ensureLoopbackHost(s.cfg.Host); err != nil {
		if !s.auth.Enabled() || s.tlsCfg == nil {
			return err
		}
	}

	var (
		ln  net.Listener
		err error
	)
	if s.tlsCfg != nil {
		ln, err = tls.Listen("tcp", s.cfg.Address(), s.tlsCfg)
	} else {
		ln, err = net.Listen("tcp", s.cfg.Address())
	}
	if err != nil {
		return fmt.Errorf("listen on %s: %w", s.cfg.Address(), err)
	}

	s.mu.Lock()
	s.listener = ln
	s.stopping.Store(false)
	s.mu.Unlock()

	s.logger.Info(
		"tcp server listening",
		"address", ln.Addr().String(),
		"max_connections", s.cfg.MaxConnections,
		"read_timeout", s.cfg.ReadTimeout.Duration.String(),
		"write_timeout", s.cfg.WriteTimeout.Duration.String(),
		"max_request_bytes", s.limits.MaxRequestBytes,
		"max_bulk_bytes", s.limits.MaxBulkBytes,
		"max_array_elements", s.limits.MaxArrayElements,
		"max_nesting_depth", s.limits.MaxNestingDepth,
	)

	s.wg.Add(1)
	go s.acceptLoop(ln)
	return nil
}

// Stop closes the listener, closes active client connections, and waits for all
// server goroutines to exit until ctx expires.
func (s *TCPServer) Stop(ctx context.Context) error {
	s.stopping.Store(true)

	s.mu.Lock()
	ln := s.listener
	s.listener = nil
	conns := make([]net.Conn, 0, len(s.conns))
	for conn := range s.conns {
		conns = append(conns, conn)
	}
	s.mu.Unlock()

	var errs []error
	if ln != nil {
		if err := ln.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			errs = append(errs, fmt.Errorf("close listener: %w", err))
		}
	}

	for _, conn := range conns {
		_ = conn.Close()
	}

	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		return errors.Join(errs...)
	case <-ctx.Done():
		errs = append(errs, ctx.Err())
		return errors.Join(errs...)
	}
}

func (s *TCPServer) acceptLoop(ln net.Listener) {
	defer s.wg.Done()

	for {
		conn, err := ln.Accept()
		if err != nil {
			if s.stopping.Load() || errors.Is(err, net.ErrClosed) {
				return
			}
			var netErr net.Error
			if errors.As(err, &netErr) && netErr.Timeout() {
				continue
			}
			s.logger.Error("tcp accept error", "error", err)
			continue
		}

		select {
		case s.connSem <- struct{}{}:
			s.trackConn(conn)
			s.wg.Add(1)
			go s.handleConn(conn)
		default:
			s.rejectMaxClients(conn)
		}
	}
}

func (s *TCPServer) rejectMaxClients(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	_ = conn.SetWriteDeadline(time.Now().Add(time.Second))
	w := protocol.NewWriter(conn)
	_ = w.WriteValue(protocol.ErrorValue("ERR max number of clients reached"))
	_ = w.Flush()
	s.logger.Warn("rejected client: max connections reached", "remote", conn.RemoteAddr().String())
}

func (s *TCPServer) trackConn(conn net.Conn) {
	s.mu.Lock()
	s.conns[conn] = struct{}{}
	s.mu.Unlock()
}

func (s *TCPServer) untrackConn(conn net.Conn) {
	s.mu.Lock()
	delete(s.conns, conn)
	s.mu.Unlock()
}

func (s *TCPServer) handleConn(conn net.Conn) {
	defer s.wg.Done()
	defer func() { <-s.connSem }()
	defer s.untrackConn(conn)
	defer func() { _ = conn.Close() }()

	reader := protocol.NewReader(conn, s.limits)
	writer := protocol.NewWriter(conn)
	remoteHost, _, err := net.SplitHostPort(conn.RemoteAddr().String())
	if err != nil {
		remoteHost = conn.RemoteAddr().String()
	}
	cs := &connState{
		id:            s.nextConnID.Add(1),
		conn:          conn,
		writer:        writer,
		writeTO:       s.cfg.WriteTimeout.Duration,
		maxRespBytes:  s.maxRespBytes,
		limiter:       security.NewRateLimiter(s.cfg.MaxRequestsPerSec),
		clientKey:     remoteHost,
		authenticated: !s.auth.Enabled(),
		user:          &security.User{Username: "default", Role: security.RoleAdmin},
	}
	defer s.cleanupConnState(cs)

	for {
		if s.stopping.Load() {
			return
		}

		if err := conn.SetReadDeadline(time.Now().Add(s.cfg.ReadTimeout.Duration)); err != nil {
			return
		}

		name, args, err := reader.ReadCommand()
		if err != nil {
			if s.stopping.Load() || errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) {
				return
			}
			var netErr net.Error
			if errors.As(err, &netErr) && netErr.Timeout() {
				s.logger.Debug("closing idle client connection", "remote", conn.RemoteAddr().String())
				return
			}

			_ = cs.writeValue(protocol.ErrorValue("ERR "+sanitizeHeader(err.Error())), true)
			s.logger.Debug("closing client connection after protocol error", "remote", conn.RemoteAddr().String(), "error", err)
			return
		}

		if !cs.limiter.Allow(time.Now()) {
			s.rateLimited.Add(1)
			if err := cs.writeValue(protocol.ErrorValue("ERR rate limit exceeded"), true); err != nil {
				return
			}
			continue
		}

		s.totalCommands.Add(1)
		flush := reader.Buffered() == 0
		upper := strings.ToUpper(strings.TrimSpace(name))

		// Handle AUTH, ACL, and INFO without logging credential arguments.
		if handled, herr := s.handleSecurityAndInfo(cs, upper, args, flush); handled {
			if herr != nil {
				return
			}
			continue
		}

		if s.auth.Enabled() && !cs.authenticated {
			if err := cs.writeValue(protocol.ErrorValue("NOAUTH Authentication required."), flush); err != nil {
				return
			}
			continue
		}

		if err := security.CheckPermission(cs.user.Role, upper); err != nil {
			if werr := cs.writeValue(protocol.ErrorValue(err.Error()), flush); werr != nil {
				return
			}
			continue
		}

		// Handle replication commands (REPLSYNC, REPLICAOF, ROLE).
		if handled, herr := s.handleReplicationCommand(cs, upper, args, flush); handled {
			if herr != nil {
				return
			}
			continue
		}

		// Reject client write commands on read-only replicas.
		if s.repl != nil && s.repl.IsReplica() && !isReadOnlyCommand(upper) && upper != "AUTH" && upper != "QUIT" {
			if err := cs.writeValue(protocol.ErrorValue("READONLY You can't write against a read only replica."), flush); err != nil {
				return
			}
			continue
		}

		if handled, herr := s.handleSpecialCommand(cs, name, args, flush); handled {
			if herr != nil {
				return
			}
			continue
		}

		s.mu.Lock()
		guard := s.writeGuard
		s.mu.Unlock()

		var (
			res     engine.Result
			execErr error
		)
		s.txMu.RLock()
		// When a persistence error is latched, reject mutating commands before
		// execution so in-memory state does not diverge from disk; allow reads.
		if guard != nil && !isReadOnlyCommand(name) {
			if derr := guard(); derr != nil {
				execErr = fmt.Errorf("persistence error: %w", derr)
			}
		}
		if execErr == nil {
			t0 := time.Now()
			res, execErr = s.executor.Execute(name, args)
			s.latency.Record(time.Since(t0))
			if execErr == nil && guard != nil && !isReadOnlyCommand(name) {
				if derr := guard(); derr != nil {
					execErr = fmt.Errorf("persistence error: %w", derr)
				}
			}
		}
		s.txMu.RUnlock()

		var resp protocol.Value
		if execErr != nil {
			resp = ErrorToValue(execErr)
		} else {
			resp = ResultToValue(res)
		}

		if err := cs.writeValue(resp, flush); err != nil {
			return
		}
	}
}

func ensureLoopbackHost(host string) error {
	trimmed := strings.TrimSpace(host)
	if trimmed == "" {
		return fmt.Errorf("%w: host is empty", ErrNonLoopbackHost)
	}
	if strings.EqualFold(trimmed, "localhost") {
		return nil
	}
	if ip := net.ParseIP(trimmed); ip != nil {
		if ip.IsLoopback() {
			return nil
		}
		return fmt.Errorf("%w: %q is not a loopback address", ErrNonLoopbackHost, trimmed)
	}

	ips, err := net.LookupIP(trimmed)
	if err != nil || len(ips) == 0 {
		return fmt.Errorf("%w: cannot resolve %q as loopback", ErrNonLoopbackHost, trimmed)
	}
	for _, ip := range ips {
		if !ip.IsLoopback() {
			return fmt.Errorf("%w: %q resolves to non-loopback address %s", ErrNonLoopbackHost, trimmed, ip.String())
		}
	}
	return nil
}

func isReadOnlyCommand(name string) bool {
	switch strings.ToUpper(strings.TrimSpace(name)) {
	case "PING", "ECHO", "GET", "MGET", "EXISTS", "TYPE", "DBSIZE",
		"LRANGE", "LLEN", "LINDEX",
		"HGET", "HEXISTS", "HGETALL", "HLEN", "HKEYS", "HVALS",
		"SISMEMBER", "SMEMBERS", "SCARD", "SUNION", "SINTER", "SDIFF",
		"ZSCORE", "ZCARD", "ZRANK", "ZREVRANK", "ZRANGE", "ZREVRANGE",
		"TTL", "PTTL", "LASTSAVE", "ROLE", "INFO":
		return true
	default:
		return false
	}
}
