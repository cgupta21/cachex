package server

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"cachex/internal/config"
	"cachex/internal/engine"
	"cachex/internal/protocol"
	"cachex/internal/security"
	"cachex/internal/storage"
)

func TestTCPAuthACLAndInfo(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Port = 0
	cfg.LogLevel = "error"
	logger, _ := config.NewLogger(cfg, &bytes.Buffer{})
	store := storage.NewMemoryStore()
	eng := engine.NewEngine(store)
	srv := NewTCPServer(cfg, logger, eng)
	am := security.NewAuthManager([]security.UserSpec{
		{Username: "admin", Password: "admin-secret-value", Role: security.RoleAdmin},
		{Username: "ro", Password: "ro-secret-value", Role: security.RoleReadOnly},
	}, 5, time.Minute)
	srv.SetAuth(am)

	if err := srv.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = srv.Stop(context.Background()) }()

	_, r, w := dialClient(t, srv.Addr())

	// Unauthenticated command rejected.
	if got := sendCmd(t, r, w, "GET", []byte("k")); got.Type != protocol.TypeError || !strings.HasPrefix(got.Str, "NOAUTH") {
		t.Fatalf("expected NOAUTH, got %+v", got)
	}

	// Auth as read-only user.
	if got := sendCmd(t, r, w, "AUTH", []byte("ro"), []byte("ro-secret-value")); got.Str != "OK" {
		t.Fatalf("AUTH ro failed: %+v", got)
	}
	if got := sendCmd(t, r, w, "ACL", []byte("WHOAMI")); string(got.Bulk) != "ro" {
		t.Fatalf("ACL WHOAMI failed: %+v", got)
	}
	if got := sendCmd(t, r, w, "SET", []byte("k"), []byte("v")); got.Type != protocol.TypeError || !strings.HasPrefix(got.Str, "NOPERM") {
		t.Fatalf("expected NOPERM on SET for ro, got %+v", got)
	}
	if got := sendCmd(t, r, w, "ACL", []byte("LIST")); got.Type != protocol.TypeError || !strings.HasPrefix(got.Str, "NOPERM") {
		t.Fatalf("expected NOPERM on ACL LIST for ro, got %+v", got)
	}

	// Auth as admin user.
	if got := sendCmd(t, r, w, "AUTH", []byte("admin"), []byte("admin-secret-value")); got.Str != "OK" {
		t.Fatalf("AUTH admin failed: %+v", got)
	}
	aclList := sendCmd(t, r, w, "ACL", []byte("LIST"))
	if aclList.Type != protocol.TypeArray || len(aclList.Array) != 2 {
		t.Fatalf("unexpected ACL LIST: %+v", aclList)
	}
	for _, entry := range aclList.Array {
		if strings.Contains(string(entry.Bulk), "secret") {
			t.Fatalf("ACL LIST leaked password: %q", entry.Bulk)
		}
	}

	// INFO exposes all 8 sections without secrets.
	info := sendCmd(t, r, w, "INFO")
	text := string(info.Bulk)
	for _, sec := range []string{"# Server", "# Clients", "# Memory", "# Persistence", "# Stats", "# CPU", "# Keyspace", "# Security"} {
		if !strings.Contains(text, sec) {
			t.Fatalf("INFO missing section %s: %q", sec, text)
		}
	}
	if strings.Contains(text, "secret") {
		t.Fatalf("INFO leaked secret: %q", text)
	}
	secInfo := sendCmd(t, r, w, "INFO", []byte("Security"))
	if !strings.Contains(string(secInfo.Bulk), "auth_enabled:true") {
		t.Fatalf("unexpected INFO Security: %q", secInfo.Bulk)
	}
}

func TestTCPTLSAndNonLoopbackGuard(t *testing.T) {
	// Non-loopback host rejected without AUTH + TLS.
	badCfg := config.DefaultConfig()
	badCfg.Host = "0.0.0.0"
	badSrv := NewTCPServer(badCfg, nil, engine.NewEngine(storage.NewMemoryStore()))
	if err := badSrv.Start(context.Background()); !errors.Is(err, ErrNonLoopbackHost) {
		t.Fatalf("expected ErrNonLoopbackHost without AUTH+TLS, got %v", err)
	}

	// Generate self-signed cert for real TLS handshake verification.
	dir := t.TempDir()
	priv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, _ := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	keyDER, _ := x509.MarshalECPrivateKey(priv)
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	certPath := filepath.Join(dir, "srv.crt")
	keyPath := filepath.Join(dir, "srv.key")
	_ = os.WriteFile(certPath, certPEM, 0o600)
	_ = os.WriteFile(keyPath, keyPEM, 0o600)

	tlsCfg, err := security.LoadTLSConfig(certPath, keyPath, "")
	if err != nil {
		t.Fatalf("LoadTLSConfig: %v", err)
	}

	cfg := config.DefaultConfig()
	cfg.Port = 0
	cfg.LogLevel = "error"
	logger, _ := config.NewLogger(cfg, &bytes.Buffer{})
	srv := NewTCPServer(cfg, logger, engine.NewEngine(storage.NewMemoryStore()))
	srv.SetTLSConfig(tlsCfg)
	if err := srv.Start(context.Background()); err != nil {
		t.Fatalf("Start TLS: %v", err)
	}
	defer func() { _ = srv.Stop(context.Background()) }()

	// Trusted client connects and runs PING.
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(certPEM)
	conn, err := tls.Dial("tcp", srv.Addr(), &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12})
	if err != nil {
		t.Fatalf("TLS dial: %v", err)
	}
	defer func() { _ = conn.Close() }()
	r := protocol.NewReader(conn, protocol.DefaultLimits())
	w := protocol.NewWriter(conn)
	if got := sendCmd(t, r, w, "PING"); got.Str != "PONG" {
		t.Fatalf("TLS PING failed: %+v", got)
	}
}

func TestTCPResourceLimits(t *testing.T) {
	srv, _, cancel, done := startTestTCPServer(t, func(cfg *config.Config) {
		cfg.MaxRequestsPerSec = 3
		cfg.MaxTxQueueBytes = 10
		cfg.MaxResponseBytes = 50
		cfg.MaxSubscriptions = 1
	})
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Fatalf("shutdown error: %v", err)
		}
	}()

	// Response size limit.
	_, rResp, wResp := dialClient(t, srv.Addr())
	sendCmd(t, rResp, wResp, "SET", []byte("big"), []byte(strings.Repeat("x", 60)))
	if got := sendCmd(t, rResp, wResp, "GET", []byte("big")); got.Type != protocol.TypeError || !strings.Contains(got.Str, "max_response_bytes") {
		t.Fatalf("expected max_response_bytes error, got %+v", got)
	}

	// Rate limit (4th request within 1s rejected).
	_, rRL, wRL := dialClient(t, srv.Addr())
	sendCmd(t, rRL, wRL, "PING")
	sendCmd(t, rRL, wRL, "PING")
	sendCmd(t, rRL, wRL, "PING")
	if got := sendCmd(t, rRL, wRL, "PING"); got.Type != protocol.TypeError || !strings.Contains(got.Str, "rate limit") {
		t.Fatalf("expected rate limit error, got %+v", got)
	}

	// Subscription limit.
	_, rSub, wSub := dialClient(t, srv.Addr())
	sendCmd(t, rSub, wSub, "SUBSCRIBE", []byte("c1"))
	if got := sendCmd(t, rSub, wSub, "SUBSCRIBE", []byte("c2")); got.Type != protocol.TypeError || !strings.Contains(got.Str, "max subscriptions") {
		t.Fatalf("expected max subscriptions error, got %+v", got)
	}
}
