package mgmt

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"cachex/internal/config"
	"cachex/internal/engine"
	"cachex/internal/security"
	"cachex/internal/server"
	"cachex/internal/storage"
)

func newTestMgmtServer(t *testing.T) (*Server, *storage.MemoryStore) {
	t.Helper()
	cfg := config.DefaultConfig()
	cfg.MgmtEnabled = true
	cfg.MgmtHost = "127.0.0.1"
	cfg.MgmtPort = 0
	cfg.LogLevel = "error"
	cfg.AuthAdminPassword = "admin-very-secret-password"
	cfg.AuthReadOnlyPassword = "ro-very-secret-password"

	logger, _ := config.NewLogger(cfg, &bytes.Buffer{})
	store := storage.NewMemoryStore()
	eng := engine.NewEngine(store)
	tcpSrv := server.NewTCPServer(cfg, logger, eng)
	authMgr := security.NewAuthManager([]security.UserSpec{
		{Username: "admin", Password: cfg.AuthAdminPassword, Role: security.RoleAdmin},
		{Username: "ro", Password: cfg.AuthReadOnlyPassword, Role: security.RoleReadOnly},
	}, 5, time.Minute)

	srv := NewServer(Dependencies{
		Config:      cfg,
		Store:       store,
		Engine:      eng,
		TCPServer:   tcpSrv,
		Auth:        authMgr,
		Logger:      logger,
		SSEInterval: 20 * time.Millisecond,
	})
	return srv, store
}

func doLogin(t *testing.T, h http.Handler, user, pass string) (*http.Cookie, string) {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"username": user, "password": pass})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewReader(body))
	req.Host = "127.0.0.1:6381"
	req.RemoteAddr = "127.0.0.1:50000"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("login(%s) failed: status=%d body=%s", user, rec.Code, rec.Body.String())
	}
	var resp struct {
		CSRFToken string `json:"csrf_token"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 || !cookies[0].HttpOnly {
		t.Fatalf("expected HttpOnly session cookie, got %+v", cookies)
	}
	return cookies[0], resp.CSRFToken
}

func TestMgmtLoopbackSecurityHeadersHostAndOrigin(t *testing.T) {
	srv, _ := newTestMgmtServer(t)
	h := srv.Handler()

	// Non-loopback start rejected.
	badCfg := srv.deps.Config
	badCfg.MgmtHost = "0.0.0.0"
	badSrv := NewServer(Dependencies{Config: badCfg, Store: srv.deps.Store, Engine: srv.deps.Engine, Auth: srv.deps.Auth})
	if err := badSrv.Start(context.Background()); err == nil {
		t.Fatal("expected non-loopback mgmt host to be rejected")
	}

	// Security headers on health check.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
	req.Host = "127.0.0.1:6381"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("health failed: %d", rec.Code)
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" || rec.Header().Get("X-Frame-Options") != "DENY" {
		t.Fatalf("missing security headers: %+v", rec.Header())
	}

	// Host header DNS rebinding rejected.
	req = httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
	req.Host = "evil.example.com"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-loopback Host, got %d", rec.Code)
	}

	// Cross-origin POST rejected.
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{}`))
	req.Host = "127.0.0.1:6381"
	req.Header.Set("Origin", "https://evil.example.com")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-origin POST, got %d", rec.Code)
	}
}

func TestMgmtAuthCSRFAuthorizationAndEndpoints(t *testing.T) {
	srv, store := newTestMgmtServer(t)
	h := srv.Handler()

	// Unauthenticated access rejected.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/overview", nil)
	req.Host = "127.0.0.1:6381"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 unauthenticated, got %d", rec.Code)
	}

	// Login as admin.
	adminCookie, adminCSRF := doLogin(t, h, "admin", "admin-very-secret-password")

	// PUT without CSRF token rejected.
	req = httptest.NewRequest(http.MethodPut, "/api/v1/keys/k1", strings.NewReader(`{"value":"v1"}`))
	req.Host = "127.0.0.1:6381"
	req.AddCookie(adminCookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 missing CSRF, got %d", rec.Code)
	}

	// PUT with valid CSRF succeeds.
	req = httptest.NewRequest(http.MethodPut, "/api/v1/keys/k1", strings.NewReader(`{"value":"v1","ttl_seconds":60}`))
	req.Host = "127.0.0.1:6381"
	req.AddCookie(adminCookie)
	req.Header.Set("X-CSRF-Token", adminCSRF)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT key failed: %d %s", rec.Code, rec.Body.String())
	}

	// Paginated keys.
	store.Set("k2", storage.StringEntry([]byte("v2")))
	req = httptest.NewRequest(http.MethodGet, "/api/v1/keys?prefix=k&limit=1", nil)
	req.Host = "127.0.0.1:6381"
	req.AddCookie(adminCookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"next_cursor":1`) {
		t.Fatalf("unexpected keys page: %d %s", rec.Code, rec.Body.String())
	}

	// Redacted config must NEVER contain passwords.
	req = httptest.NewRequest(http.MethodGet, "/api/v1/config", nil)
	req.Host = "127.0.0.1:6381"
	req.AddCookie(adminCookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if strings.Contains(rec.Body.String(), "very-secret") {
		t.Fatalf("config leaked secret: %s", rec.Body.String())
	}

	// All read endpoints return 200.
	for _, ep := range []string{"/api/v1/overview", "/api/v1/keys/k1", "/api/v1/memory", "/api/v1/persistence", "/api/v1/clients", "/api/v1/security", "/api/v1/auth/me"} {
		req = httptest.NewRequest(http.MethodGet, ep, nil)
		req.Host = "127.0.0.1:6381"
		req.AddCookie(adminCookie)
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s failed: %d %s", ep, rec.Code, rec.Body.String())
		}
	}

	// POST /api/v1/commands executes GET.
	req = httptest.NewRequest(http.MethodPost, "/api/v1/commands", strings.NewReader(`{"command":"GET","args":["k1"]}`))
	req.Host = "127.0.0.1:6381"
	req.AddCookie(adminCookie)
	req.Header.Set("X-CSRF-Token", adminCSRF)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"result":"v1"`) {
		t.Fatalf("POST commands GET failed: %d %s", rec.Code, rec.Body.String())
	}

	// Read-only role denied on PUT and DELETE.
	roCookie, roCSRF := doLogin(t, h, "ro", "ro-very-secret-password")
	req = httptest.NewRequest(http.MethodPut, "/api/v1/keys/k1", strings.NewReader(`{"value":"hack"}`))
	req.Host = "127.0.0.1:6381"
	req.AddCookie(roCookie)
	req.Header.Set("X-CSRF-Token", roCSRF)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for ro PUT, got %d", rec.Code)
	}

	// Logout invalidates session.
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/logout", nil)
	req.Host = "127.0.0.1:6381"
	req.AddCookie(adminCookie)
	req.Header.Set("X-CSRF-Token", adminCSRF)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("logout failed: %d", rec.Code)
	}
	req = httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	req.Host = "127.0.0.1:6381"
	req.AddCookie(adminCookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 after logout, got %d", rec.Code)
	}
}

func TestMgmtSSEStreamAndCleanup(t *testing.T) {
	srv, _ := newTestMgmtServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Login via live httptest server.
	body, _ := json.Marshal(map[string]string{"username": "admin", "password": "admin-very-secret-password"})
	loginResp, err := http.Post(ts.URL+"/api/v1/auth/login", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("login POST: %v", err)
	}
	cookies := loginResp.Cookies()
	_ = loginResp.Body.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/v1/events", nil)
	req.AddCookie(cookies[0])

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("SSE GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("expected text/event-stream, got %q", resp.Header.Get("Content-Type"))
	}
	scanner := bufio.NewScanner(resp.Body)
	gotEvent := false
	for scanner.Scan() {
		if strings.HasPrefix(scanner.Text(), "event: metrics") {
			gotEvent = true
			cancel()
			break
		}
	}
	if !gotEvent {
		t.Fatal("expected at least one SSE metrics event")
	}
}
