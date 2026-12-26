// Package mgmt implements CACHEX's separate, loopback-only HTTP Management
// API with session authentication, CSRF protection, Host/Origin validation,
// role-based authorization, SSE live metrics, and redacted configuration output.
package mgmt

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"cachex/internal/config"
	"cachex/internal/engine"
	"cachex/internal/persistence"
	"cachex/internal/replication"
	"cachex/internal/security"
	"cachex/internal/server"
	"cachex/internal/storage"
)

const (
	sessionCookieName = "cachex_session"
	maxBodyBytes      = 1 << 20
	sessionTTL        = 30 * time.Minute
)

type session struct {
	id        string
	csrfToken string
	user      *security.User
	expiresAt time.Time
}

// Dependencies wires existing CACHEX subsystems into the management API without
// bypassing authorization or durability controls.
type Dependencies struct {
	Config      config.Config
	Store       *storage.MemoryStore
	Engine      *engine.Engine
	TCPServer   *server.TCPServer
	Persistence *persistence.Manager
	Replication *replication.Manager
	Auth        *security.AuthManager
	Logger      *slog.Logger
	SSEInterval time.Duration
	StaticDir   string
}

// Server serves the loopback-only HTTP management API as a server.Component.
type Server struct {
	deps       Dependencies
	logger     *slog.Logger
	startedAt  time.Time
	httpServer *http.Server

	mu       sync.Mutex
	listener net.Listener
	sessions map[string]*session
}

// NewServer constructs a management HTTP Server.
func NewServer(deps Dependencies) *Server {
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	if deps.SSEInterval <= 0 {
		deps.SSEInterval = time.Second
	}
	s := &Server{
		deps:      deps,
		logger:    logger,
		startedAt: time.Now(),
		sessions:  make(map[string]*session),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/health", s.handleHealth)
	mux.HandleFunc("POST /api/v1/auth/login", s.handleLogin)
	mux.HandleFunc("POST /api/v1/auth/logout", s.withAuth(true, s.handleLogout))
	mux.HandleFunc("GET /api/v1/auth/me", s.withAuth(false, s.handleMe))
	mux.HandleFunc("GET /api/v1/overview", s.withAuth(false, s.handleOverview))
	mux.HandleFunc("GET /api/v1/events", s.withAuth(false, s.handleSSEEvents))
	mux.HandleFunc("GET /api/v1/keys", s.withAuth(false, s.handleListKeys))
	mux.HandleFunc("GET /api/v1/keys/{key}", s.withAuth(false, s.handleGetKey))
	mux.HandleFunc("PUT /api/v1/keys/{key}", s.withAuth(true, s.handlePutKey))
	mux.HandleFunc("DELETE /api/v1/keys/{key}", s.withAuth(true, s.handleDeleteKey))
	mux.HandleFunc("POST /api/v1/commands", s.withAuth(true, s.handleCommand))
	mux.HandleFunc("GET /api/v1/memory", s.withAuth(false, s.handleMemory))
	mux.HandleFunc("GET /api/v1/persistence", s.withAuth(false, s.handlePersistence))
	mux.HandleFunc("POST /api/v1/persistence/snapshot", s.withAuth(true, s.handleSnapshot))
	mux.HandleFunc("GET /api/v1/clients", s.withAuth(false, s.handleClients))
	mux.HandleFunc("GET /api/v1/security", s.withAuth(false, s.handleSecurity))
	mux.HandleFunc("GET /api/v1/replication", s.withAuth(false, s.handleReplication))
	mux.HandleFunc("GET /api/v1/config", s.withAuth(false, s.handleConfig))

	if deps.StaticDir != "" {
		mux.Handle("/", s.staticHandler(deps.StaticDir))
	}

	s.httpServer = &http.Server{
		Handler:           s.securityMiddleware(mux),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	return s
}

// Name implements server.Component.
func (s *Server) Name() string { return "mgmt-http" }

// Addr returns the bound listener address, or empty string when stopped.
func (s *Server) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.listener == nil {
		return ""
	}
	return s.listener.Addr().String()
}

// Handler returns the root HTTP handler (used by httptest tests).
func (s *Server) Handler() http.Handler {
	return s.httpServer.Handler
}

// Start binds the loopback-only HTTP listener and begins serving requests.
func (s *Server) Start(_ context.Context) error {
	if err := ensureLoopback(s.deps.Config.MgmtHost); err != nil {
		return err
	}
	addr := net.JoinHostPort(s.deps.Config.MgmtHost, strconv.Itoa(s.deps.Config.MgmtPort))
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("listen mgmt API on %s: %w", addr, err)
	}
	s.mu.Lock()
	s.listener = ln
	s.mu.Unlock()

	s.logger.Info("management HTTP API listening", "address", ln.Addr().String())
	go func() {
		if err := s.httpServer.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			s.logger.Error("management HTTP server error", "error", err)
		}
	}()
	return nil
}

// Stop gracefully shuts down the HTTP management server.
func (s *Server) Stop(ctx context.Context) error {
	s.mu.Lock()
	s.listener = nil
	s.mu.Unlock()
	return s.httpServer.Shutdown(ctx)
}

func (s *Server) securityMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Security headers on every response.
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			h.Set("Content-Security-Policy", "default-src 'none'")
		} else {
			h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self' data:; connect-src 'self'")
		}

		// Host validation to defend against DNS rebinding.
		host := r.Host
		if hp, _, err := net.SplitHostPort(host); err == nil {
			host = hp
		}
		if host != "" && ensureLoopback(host) != nil {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden host"})
			return
		}

		// Origin validation on state-changing methods.
		if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodDelete {
			if origin := r.Header.Get("Origin"); origin != "" {
				u, err := url.Parse(origin)
				if err != nil || ensureLoopback(u.Hostname()) != nil {
					writeJSON(w, http.StatusForbidden, map[string]string{"error": "cross-origin request rejected"})
					return
				}
			}
			r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
		}

		next.ServeHTTP(w, r)
	})
}

func (s *Server) withAuth(requireCSRF bool, next func(http.ResponseWriter, *http.Request, *security.User)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.deps.Auth.Enabled() {
			next(w, r, &security.User{Username: "default", Role: security.RoleAdmin})
			return
		}

		cookie, err := r.Cookie(sessionCookieName)
		if err != nil || cookie.Value == "" {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "authentication required"})
			return
		}

		now := time.Now()
		s.mu.Lock()
		sess, ok := s.sessions[cookie.Value]
		if ok && now.After(sess.expiresAt) {
			delete(s.sessions, cookie.Value)
			ok = false
		}
		s.mu.Unlock()
		if !ok {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid or expired session"})
			return
		}

		if requireCSRF {
			provided := r.Header.Get("X-CSRF-Token")
			if subtle.ConstantTimeCompare([]byte(provided), []byte(sess.csrfToken)) != 1 {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "invalid CSRF token"})
				return
			}
		}

		next(w, r, sess.user)
	}
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	clientHost, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		clientHost = r.RemoteAddr
	}
	u, err := s.deps.Auth.Authenticate(clientHost, req.Username, req.Password)
	if err != nil {
		status := http.StatusUnauthorized
		if errors.Is(err, security.ErrAuthRateLimited) {
			status = http.StatusTooManyRequests
		}
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}

	sid := randomToken()
	csrf := randomToken()
	s.mu.Lock()
	s.sessions[sid] = &session{
		id:        sid,
		csrfToken: csrf,
		user:      u,
		expiresAt: time.Now().Add(sessionTTL),
	}
	s.mu.Unlock()

	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    sid,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   s.deps.Config.TLSEnabled,
		MaxAge:   int(sessionTTL.Seconds()),
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"username":   u.Username,
		"role":       u.Role,
		"csrf_token": csrf,
	})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request, _ *security.User) {
	if cookie, err := r.Cookie(sessionCookieName); err == nil {
		s.mu.Lock()
		delete(s.sessions, cookie.Value)
		s.mu.Unlock()
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   -1,
	})
	writeJSON(w, http.StatusOK, map[string]string{"status": "logged_out"})
}

func (s *Server) handleMe(w http.ResponseWriter, _ *http.Request, u *security.User) {
	writeJSON(w, http.StatusOK, map[string]any{"username": u.Username, "role": u.Role})
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	errLatched := s.deps.Persistence != nil && s.deps.Persistence.LastError() != nil
	status := "ok"
	code := http.StatusOK
	if errLatched {
		status = "degraded"
		code = http.StatusServiceUnavailable
	}
	writeJSON(w, code, map[string]any{
		"status":                    status,
		"uptime_seconds":            int64(time.Since(s.startedAt).Seconds()),
		"persistence_error_latched": errLatched,
	})
}

func (s *Server) handleOverview(w http.ResponseWriter, _ *http.Request, _ *security.User) {
	writeJSON(w, http.StatusOK, s.metricsPayload())
}

func (s *Server) handleSSEEvents(w http.ResponseWriter, r *http.Request, _ *security.User) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "streaming unsupported"})
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("Cache-Control", "no-store")

	send := func() bool {
		b, err := json.Marshal(s.metricsPayload())
		if err != nil {
			return false
		}
		if _, err := fmt.Fprintf(w, "event: metrics\ndata: %s\n\n", b); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}

	if !send() {
		return
	}
	ticker := time.NewTicker(s.deps.SSEInterval)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			if !send() {
				return
			}
		}
	}
}

func (s *Server) handleListKeys(w http.ResponseWriter, r *http.Request, _ *security.User) {
	q := r.URL.Query()
	prefix := q.Get("prefix")
	cursor, _ := strconv.Atoi(q.Get("cursor"))
	limit, _ := strconv.Atoi(q.Get("limit"))
	keys, next := s.deps.Store.ListKeys(prefix, cursor, limit)
	items := make([]map[string]any, len(keys))
	for i, k := range keys {
		rem, hasExp, _ := s.deps.Store.TTL(k)
		ttlMs := int64(-1)
		if hasExp {
			ttlMs = rem.Milliseconds()
		}
		items[i] = map[string]any{
			"key":    k,
			"type":   s.deps.Store.Type(k),
			"ttl_ms": ttlMs,
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"keys":        items,
		"next_cursor": next,
	})
}

func (s *Server) handleGetKey(w http.ResponseWriter, r *http.Request, u *security.User) {
	if err := security.CheckPermission(u.Role, "GET"); err != nil {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": err.Error()})
		return
	}
	key := r.PathValue("key")
	typ := s.deps.Store.Type(key)
	if typ == storage.TypeNone {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "key not found"})
		return
	}
	rem, hasExp, _ := s.deps.Store.TTL(key)
	ttlMs := int64(-1)
	if hasExp {
		ttlMs = rem.Milliseconds()
	}
	var value any
	switch typ {
	case storage.TypeString:
		if e, ok := s.deps.Store.Get(key); ok {
			value = string(e.Data)
		}
	case storage.TypeList:
		s.deps.Store.ReadKey(key, func(e storage.Entry, ok bool) {
			if ok && e.List != nil {
				raw := e.List.Range(0, 99)
				out := make([]string, len(raw))
				for i, b := range raw {
					out[i] = string(b)
				}
				value = out
			}
		})
	case storage.TypeHash:
		s.deps.Store.ReadKey(key, func(e storage.Entry, ok bool) {
			if ok && e.Hash != nil {
				pairs := e.Hash.GetAll()
				out := make(map[string]string, len(pairs))
				for _, p := range pairs {
					out[p.Key] = string(p.Value)
				}
				value = out
			}
		})
	case storage.TypeSet:
		s.deps.Store.ReadKey(key, func(e storage.Entry, ok bool) {
			if ok && e.Set != nil {
				value = e.Set.Members()
			}
		})
	case storage.TypeZSet:
		s.deps.Store.ReadKey(key, func(e storage.Entry, ok bool) {
			if ok && e.ZSet != nil {
				entries := e.ZSet.Range(0, 99)
				out := make([]map[string]any, len(entries))
				for i, ze := range entries {
					out[i] = map[string]any{"member": ze.Member, "score": ze.Score}
				}
				value = out
			}
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"key":    key,
		"type":   typ,
		"ttl_ms": ttlMs,
		"value":  value,
	})
}

func (s *Server) handlePutKey(w http.ResponseWriter, r *http.Request, u *security.User) {
	if err := security.CheckPermission(u.Role, "SET"); err != nil {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": err.Error()})
		return
	}
	if s.deps.Persistence != nil {
		if err := s.deps.Persistence.LastError(); err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "persistence error: " + err.Error()})
			return
		}
	}
	key := r.PathValue("key")
	var req struct {
		Value      string `json:"value"`
		TTLSeconds int64  `json:"ttl_seconds"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	args := [][]byte{[]byte(key), []byte(req.Value)}
	if req.TTLSeconds > 0 {
		args = append(args, []byte("EX"), []byte(strconv.FormatInt(req.TTLSeconds, 10)))
	}
	res, err := s.execCommand("SET", args)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": res.Str})
}

func (s *Server) handleDeleteKey(w http.ResponseWriter, r *http.Request, u *security.User) {
	if err := security.CheckPermission(u.Role, "DEL"); err != nil {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": err.Error()})
		return
	}
	if s.deps.Persistence != nil {
		if err := s.deps.Persistence.LastError(); err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "persistence error: " + err.Error()})
			return
		}
	}
	key := r.PathValue("key")
	res, err := s.execCommand("DEL", [][]byte{[]byte(key)})
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": res.Int})
}

func (s *Server) handleCommand(w http.ResponseWriter, r *http.Request, u *security.User) {
	var req struct {
		Command string   `json:"command"`
		Args    []string `json:"args"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	upper := strings.ToUpper(strings.TrimSpace(req.Command))
	if upper == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "command must not be empty"})
		return
	}
	if err := security.CheckPermission(u.Role, upper); err != nil {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": err.Error()})
		return
	}
	rawArgs := make([][]byte, len(req.Args))
	for i, a := range req.Args {
		rawArgs[i] = []byte(a)
	}
	res, err := s.execCommand(upper, rawArgs)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": engineResultJSON(res)})
}

func (s *Server) execCommand(name string, args [][]byte) (engine.Result, error) {
	if s.deps.TCPServer != nil {
		return s.deps.TCPServer.ExecuteShared(name, args)
	}
	return s.deps.Engine.Execute(name, args)
}

func (s *Server) staticHandler(dir string) http.Handler {
	cleanDir := filepath.Clean(dir)
	fs := http.FileServer(http.Dir(cleanDir))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rel := strings.TrimPrefix(filepath.Clean(r.URL.Path), string(filepath.Separator))
		full := filepath.Join(cleanDir, rel)
		if info, err := os.Stat(full); err == nil && !info.IsDir() {
			fs.ServeHTTP(w, r)
			return
		}
		index := filepath.Join(cleanDir, "index.html")
		if _, err := os.Stat(index); err == nil {
			http.ServeFile(w, r, index)
			return
		}
		http.NotFound(w, r)
	})
}

func (s *Server) handleMemory(w http.ResponseWriter, _ *http.Request, _ *security.User) {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	snap := s.deps.Store.Metrics().Snapshot()
	writeJSON(w, http.StatusOK, map[string]any{
		"logical_used_bytes":  s.deps.Store.MemoryUsage(),
		"max_memory_bytes":    s.deps.Config.MaxMemoryBytes,
		"eviction_policy":     s.deps.Config.EvictionPolicy,
		"evicted_keys":        snap.EvictedKeys,
		"expired_keys":        snap.ExpiredKeys,
		"go_heap_alloc_bytes": ms.HeapAlloc,
		"go_sys_bytes":        ms.Sys,
	})
}

func (s *Server) handlePersistence(w http.ResponseWriter, _ *http.Request, _ *security.User) {
	var lastSave int64
	errLatched := false
	if s.deps.Persistence != nil {
		lastSave = s.deps.Persistence.LastSave()
		errLatched = s.deps.Persistence.LastError() != nil
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"aof_enabled":               s.deps.Config.AOFEnabled,
		"aof_fsync":                 s.deps.Config.AOFFsync,
		"snapshot_enabled":          s.deps.Config.SnapshotEnabled,
		"last_save_time":            lastSave,
		"persistence_error_latched": errLatched,
	})
}

func (s *Server) handleSnapshot(w http.ResponseWriter, _ *http.Request, u *security.User) {
	if err := security.CheckPermission(u.Role, "SAVE"); err != nil {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": err.Error()})
		return
	}
	if s.deps.Persistence == nil || !s.deps.Persistence.Enabled() {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "persistence is not enabled"})
		return
	}
	if err := s.deps.Persistence.Save(); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":         "saved",
		"last_save_time": s.deps.Persistence.LastSave(),
	})
}

func (s *Server) handleClients(w http.ResponseWriter, _ *http.Request, _ *security.User) {
	active := 0
	if s.deps.TCPServer != nil {
		active = s.deps.TCPServer.ActiveConnections()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"connected_clients": active,
		"max_connections":   s.deps.Config.MaxConnections,
	})
}

func (s *Server) handleSecurity(w http.ResponseWriter, _ *http.Request, u *security.User) {
	resp := map[string]any{
		"auth_enabled":  s.deps.Auth.Enabled(),
		"tls_enabled":   s.deps.Config.TLSEnabled,
		"loopback_only": ensureLoopback(s.deps.Config.Host) == nil,
		"auth_failures": s.deps.Auth.Failures(),
	}
	if u.Role == security.RoleAdmin {
		resp["acl"] = s.deps.Auth.ACLList()
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleReplication(w http.ResponseWriter, _ *http.Request, _ *security.User) {
	if s.deps.Replication == nil {
		writeJSON(w, http.StatusOK, replication.Status{
			Role:              string(replication.RolePrimary),
			LinkStatus:        "down",
			SyncState:         string(replication.SyncDisconnected),
			ConnectedReplicas: []replication.ReplicaInfo{},
		})
		return
	}
	writeJSON(w, http.StatusOK, s.deps.Replication.Status())
}

func (s *Server) handleConfig(w http.ResponseWriter, _ *http.Request, _ *security.User) {
	c := s.deps.Config
	writeJSON(w, http.StatusOK, map[string]any{
		"host":                 c.Host,
		"port":                 c.Port,
		"mgmt_enabled":         c.MgmtEnabled,
		"mgmt_host":            c.MgmtHost,
		"mgmt_port":            c.MgmtPort,
		"log_level":            c.LogLevel,
		"log_format":           c.LogFormat,
		"max_connections":      c.MaxConnections,
		"max_memory_bytes":     c.MaxMemoryBytes,
		"eviction_policy":      c.EvictionPolicy,
		"aof_enabled":          c.AOFEnabled,
		"aof_fsync":            c.AOFFsync,
		"snapshot_enabled":     c.SnapshotEnabled,
		"tls_enabled":          c.TLSEnabled,
		"auth_enabled":         s.deps.Auth.Enabled(),
		"max_requests_per_sec": c.MaxRequestsPerSec,
		"max_tx_queue_bytes":   c.MaxTxQueueBytes,
		"max_response_bytes":   c.MaxResponseBytes,
		"max_subscriptions":    c.MaxSubscriptions,
	})
}

func (s *Server) metricsPayload() map[string]any {
	snap := s.deps.Store.Metrics().Snapshot()
	active := 0
	var p50, p95, p99, p999 float64
	var totalOps int64
	if s.deps.TCPServer != nil {
		active = s.deps.TCPServer.ActiveConnections()
		lat := s.deps.TCPServer.LatencySnapshot()
		p50 = lat.P50Micros
		p95 = lat.P95Micros
		p99 = lat.P99Micros
		p999 = lat.P999Micros
		totalOps = lat.TotalOps
	}
	hitRatio := 0.0
	if total := snap.CacheHits + snap.CacheMisses; total > 0 {
		hitRatio = float64(snap.CacheHits) / float64(total)
	}
	return map[string]any{
		"timestamp":          time.Now().UnixMilli(),
		"uptime_seconds":     int64(time.Since(s.startedAt).Seconds()),
		"keys":               s.deps.Store.Size(),
		"expires_heap":       s.deps.Store.ExpHeapSize(),
		"connected_clients":  active,
		"logical_used_bytes": s.deps.Store.MemoryUsage(),
		"cache_hits":         snap.CacheHits,
		"cache_misses":       snap.CacheMisses,
		"cache_hit_ratio":    hitRatio,
		"expired_keys":       snap.ExpiredKeys,
		"evicted_keys":       snap.EvictedKeys,
		"auth_failures":      s.deps.Auth.Failures(),
		"total_ops":          totalOps,
		"latency_p50_us":     p50,
		"latency_p95_us":     p95,
		"latency_p99_us":     p99,
		"latency_p999_us":    p999,
	}
}

func engineResultJSON(res engine.Result) any {
	switch res.Kind {
	case engine.KindNull:
		return nil
	case engine.KindSimpleString:
		return res.Str
	case engine.KindBulkString:
		return string(res.Bytes)
	case engine.KindInteger:
		return res.Int
	case engine.KindArray:
		out := make([]any, len(res.Array))
		for i, item := range res.Array {
			out[i] = engineResultJSON(item)
		}
		return out
	default:
		return nil
	}
}

func ensureLoopback(host string) error {
	trimmed := strings.TrimSpace(host)
	if trimmed == "" {
		return errors.New("management API host must not be empty")
	}
	if strings.EqualFold(trimmed, "localhost") {
		return nil
	}
	if ip := net.ParseIP(trimmed); ip != nil && ip.IsLoopback() {
		return nil
	}
	return fmt.Errorf("management API is restricted to loopback interfaces, got %q", trimmed)
}

func randomToken() string {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("mgmt: crypto/rand failed: " + err.Error())
	}
	return hex.EncodeToString(b[:])
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
