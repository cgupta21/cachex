package security

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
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
)

func TestAuthRolesRateLimitAndRedaction(t *testing.T) {
	am := NewAuthManager([]UserSpec{
		{Username: "admin", Password: "secret-admin-pass", Role: RoleAdmin},
		{Username: "rw", Password: "secret-rw-pass", Role: RoleReadWrite},
		{Username: "ro", Password: "secret-ro-pass", Role: RoleReadOnly},
	}, 2, time.Minute)

	if !am.Enabled() {
		t.Fatal("expected AuthManager enabled")
	}

	// Valid auth.
	u, err := am.Authenticate("c1", "ro", "secret-ro-pass")
	if err != nil || u.Role != RoleReadOnly {
		t.Fatalf("expected readonly auth ok, got u=%+v err=%v", u, err)
	}

	// Wrong user and wrong password return identical generic error.
	if _, err := am.Authenticate("c2", "nobody", "x"); !errors.Is(err, ErrAuthFailed) {
		t.Fatalf("expected ErrAuthFailed, got %v", err)
	}
	if _, err := am.Authenticate("c2", "admin", "wrong"); !errors.Is(err, ErrAuthFailed) {
		t.Fatalf("expected ErrAuthFailed, got %v", err)
	}
	// 3rd attempt blocked by auth rate limit.
	if _, err := am.Authenticate("c2", "admin", "secret-admin-pass"); !errors.Is(err, ErrAuthRateLimited) {
		t.Fatalf("expected ErrAuthRateLimited, got %v", err)
	}
	if am.Failures() != 3 {
		t.Fatalf("expected 3 auth failures, got %d", am.Failures())
	}

	// ACLList must never expose passwords or hashes.
	list := am.ACLList()
	joined := strings.Join(list, "\n")
	if strings.Contains(joined, "secret-admin-pass") || strings.Contains(joined, "secret-ro-pass") {
		t.Fatalf("ACLList leaked credentials: %q", joined)
	}
	if !strings.Contains(joined, "user admin on role:admin") {
		t.Fatalf("unexpected ACLList: %q", joined)
	}

	// Role permissions.
	if err := CheckPermission(RoleAdmin, "FLUSHDB"); err != nil {
		t.Fatalf("admin should be allowed FLUSHDB: %v", err)
	}
	if err := CheckPermission(RoleReadWrite, "SET"); err != nil {
		t.Fatalf("readwrite should be allowed SET: %v", err)
	}
	if err := CheckPermission(RoleReadWrite, "FLUSHDB"); !errors.Is(err, ErrNoPermission) {
		t.Fatalf("readwrite must be denied FLUSHDB, got %v", err)
	}
	if err := CheckPermission(RoleReadOnly, "GET"); err != nil {
		t.Fatalf("readonly should be allowed GET: %v", err)
	}
	if err := CheckPermission(RoleReadOnly, "SET"); !errors.Is(err, ErrNoPermission) {
		t.Fatalf("readonly must be denied SET, got %v", err)
	}
}

func TestRateLimiter(t *testing.T) {
	rl := NewRateLimiter(2)
	now := time.Now()
	if !rl.Allow(now) || !rl.Allow(now) {
		t.Fatal("first two requests should be allowed")
	}
	if rl.Allow(now) {
		t.Fatal("third request in same window should be denied")
	}
	if !rl.Allow(now.Add(time.Second)) {
		t.Fatal("request after window rollover should be allowed")
	}
}

func TestLoadTLSConfigSelfSigned(t *testing.T) {
	if _, err := LoadTLSConfig("", "", ""); err == nil {
		t.Fatal("expected error for missing TLS paths")
	}

	dir := t.TempDir()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "127.0.0.1"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		IsCA:                  true,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatalf("CreateCertificate: %v", err)
	}
	keyDER, _ := x509.MarshalECPrivateKey(priv)

	certPath := filepath.Join(dir, "server.crt")
	keyPath := filepath.Join(dir, "server.key")
	_ = os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600)
	_ = os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600)

	cfg, err := LoadTLSConfig(certPath, keyPath, certPath)
	if err != nil {
		t.Fatalf("LoadTLSConfig: %v", err)
	}
	if cfg.MinVersion < 0x0303 || cfg.ClientCAs == nil {
		t.Fatalf("unexpected TLS config: min=%x clientCAs=%v", cfg.MinVersion, cfg.ClientCAs)
	}
}

func BenchmarkAuthenticate(b *testing.B) {
	am := NewAuthManager([]UserSpec{
		{Username: "admin", Password: "bench-password", Role: RoleAdmin},
	}, 1000000, time.Minute)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = am.Authenticate("client", "admin", "bench-password")
	}
}
