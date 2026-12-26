package server

import (
	"bytes"
	"context"
	"errors"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"cachex/internal/config"
	"cachex/internal/engine"
	"cachex/internal/eviction"
	"cachex/internal/protocol"
	"cachex/internal/storage"
)

func startTestTCPServer(t *testing.T, mutate func(*config.Config)) (*TCPServer, *Lifecycle, context.CancelFunc, <-chan error) {
	t.Helper()
	cfg := config.DefaultConfig()
	cfg.Port = 0 // ephemeral port on 127.0.0.1
	cfg.LogLevel = "error"
	cfg.ShutdownTimeout = config.Duration{Duration: 2 * time.Second}
	if mutate != nil {
		mutate(&cfg)
	}

	logger, err := config.NewLogger(cfg, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("NewLogger: %v", err)
	}

	policy, err := eviction.ParsePolicy(cfg.EvictionPolicy)
	if err != nil {
		t.Fatalf("ParsePolicy: %v", err)
	}
	store := storage.NewMemoryStoreWithOptions(storage.StoreOptions{
		MaxMemoryBytes: cfg.MaxMemoryBytes,
		Policy:         policy,
	})
	eng := engine.NewEngine(store)
	tcpSrv := NewTCPServer(cfg, logger, eng)
	lc := NewLifecycle(cfg, logger, tcpSrv)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- lc.Run(ctx)
	}()

	deadline := time.Now().Add(2 * time.Second)
	for lc.State() != StateRunning && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if lc.State() != StateRunning {
		cancel()
		t.Fatalf("server did not start in time; state=%s err=%v", lc.State(), <-done)
	}

	return tcpSrv, lc, cancel, done
}

func dialClient(t *testing.T, addr string) (net.Conn, *protocol.Reader, *protocol.Writer) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		t.Fatalf("dial %s: %v", addr, err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn, protocol.NewReader(conn, protocol.DefaultLimits()), protocol.NewWriter(conn)
}

func sendCmd(t *testing.T, r *protocol.Reader, w *protocol.Writer, name string, args ...[]byte) protocol.Value {
	t.Helper()
	if err := w.WriteCommand(name, args...); err != nil {
		t.Fatalf("WriteCommand(%s): %v", name, err)
	}
	if err := w.Flush(); err != nil {
		t.Fatalf("Flush(%s): %v", name, err)
	}
	val, err := r.ReadValue()
	if err != nil {
		t.Fatalf("ReadValue(%s): %v", name, err)
	}
	return val
}

func TestResultAndErrorMapping(t *testing.T) {
	if got := ResultToValue(engine.NullResult()); got.Type != protocol.TypeBulkString || !got.Null {
		t.Fatalf("expected null bulk string, got %+v", got)
	}
	if got := ResultToValue(engine.SimpleString("OK\r\nBAD")); strings.ContainsAny(got.Str, "\r\n") {
		t.Fatalf("expected sanitized header, got %q", got.Str)
	}
	if got := ErrorToValue(&engine.CommandError{Code: engine.CodeWrongType, Message: "wrong type"}); !strings.HasPrefix(got.Str, "WRONGTYPE ") {
		t.Fatalf("expected WRONGTYPE prefix, got %q", got.Str)
	}
	if got := ErrorToValue(&engine.CommandError{Code: engine.CodeWrongArity, Message: "bad arity"}); !strings.HasPrefix(got.Str, "ERR ") {
		t.Fatalf("expected ERR prefix, got %q", got.Str)
	}
}

func TestLoopbackRestriction(t *testing.T) {
	if err := ensureLoopbackHost("127.0.0.1"); err != nil {
		t.Fatalf("expected 127.0.0.1 allowed, got %v", err)
	}
	if err := ensureLoopbackHost("::1"); err != nil {
		t.Fatalf("expected ::1 allowed, got %v", err)
	}
	if err := ensureLoopbackHost("localhost"); err != nil {
		t.Fatalf("expected localhost allowed, got %v", err)
	}
	for _, host := range []string{"0.0.0.0", "::", "192.0.2.1", ""} {
		if err := ensureLoopbackHost(host); !errors.Is(err, ErrNonLoopbackHost) {
			t.Fatalf("expected ErrNonLoopbackHost for %q, got %v", host, err)
		}
	}
}

func TestTCPServerCommandsAndBinarySafety(t *testing.T) {
	srv, _, cancel, done := startTestTCPServer(t, nil)
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Fatalf("shutdown error: %v", err)
		}
	}()

	_, r, w := dialClient(t, srv.Addr())

	if got := sendCmd(t, r, w, "PING"); got.Type != protocol.TypeSimpleString || got.Str != "PONG" {
		t.Fatalf("PING failed: %+v", got)
	}
	key := []byte("bin\x00key\xff")
	val := []byte("bin\x00val\r\n\xfe")
	if got := sendCmd(t, r, w, "SET", key, val); got.Str != "OK" {
		t.Fatalf("SET failed: %+v", got)
	}
	if got := sendCmd(t, r, w, "GET", key); got.Type != protocol.TypeBulkString || !bytes.Equal(got.Bulk, val) {
		t.Fatalf("GET binary mismatch: %+v", got)
	}
	if got := sendCmd(t, r, w, "GET", []byte("missing")); !got.Null {
		t.Fatalf("expected null for missing key, got %+v", got)
	}
	if got := sendCmd(t, r, w, "INCR", []byte("counter")); got.Type != protocol.TypeInteger || got.Int != 1 {
		t.Fatalf("INCR failed: %+v", got)
	}
	if got := sendCmd(t, r, w, "MGET", key, []byte("missing")); got.Type != protocol.TypeArray || len(got.Array) != 2 || !bytes.Equal(got.Array[0].Bulk, val) || !got.Array[1].Null {
		t.Fatalf("MGET failed: %+v", got)
	}
	if got := sendCmd(t, r, w, "UNKNOWN"); got.Type != protocol.TypeError || !strings.HasPrefix(got.Str, "ERR ") {
		t.Fatalf("expected ERR for unknown command, got %+v", got)
	}
}

func TestTCPServerAdvancedDataStructures(t *testing.T) {
	srv, _, cancel, done := startTestTCPServer(t, nil)
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Fatalf("shutdown error: %v", err)
		}
	}()

	_, r, w := dialClient(t, srv.Addr())

	if got := sendCmd(t, r, w, "RPUSH", []byte("list"), []byte("a"), []byte("b")); got.Int != 2 {
		t.Fatalf("RPUSH failed: %+v", got)
	}
	if got := sendCmd(t, r, w, "HSET", []byte("hash"), []byte("k"), []byte("v")); got.Int != 1 {
		t.Fatalf("HSET failed: %+v", got)
	}
	if got := sendCmd(t, r, w, "SADD", []byte("set"), []byte("m1"), []byte("m2")); got.Int != 2 {
		t.Fatalf("SADD failed: %+v", got)
	}
	if got := sendCmd(t, r, w, "ZADD", []byte("zset"), []byte("1.5"), []byte("alice"), []byte("2"), []byte("bob")); got.Int != 2 {
		t.Fatalf("ZADD failed: %+v", got)
	}
	if got := sendCmd(t, r, w, "ZRANGE", []byte("zset"), []byte("0"), []byte("-1"), []byte("WITHSCORES")); len(got.Array) != 4 || string(got.Array[1].Bulk) != "1.5" {
		t.Fatalf("ZRANGE WITHSCORES failed: %+v", got)
	}
	if got := sendCmd(t, r, w, "GET", []byte("zset")); got.Type != protocol.TypeError || !strings.HasPrefix(got.Str, "WRONGTYPE ") {
		t.Fatalf("expected WRONGTYPE over TCP, got %+v", got)
	}
}

func TestTCPServerExpirationAndOOM(t *testing.T) {
	srv, _, cancel, done := startTestTCPServer(t, func(cfg *config.Config) {
		cfg.MaxMemoryBytes = 100
		cfg.EvictionPolicy = "noeviction"
	})
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Fatalf("shutdown error: %v", err)
		}
	}()

	_, r, w := dialClient(t, srv.Addr())

	if got := sendCmd(t, r, w, "SET", []byte("k"), []byte("v"), []byte("EX"), []byte("30")); got.Str != "OK" {
		t.Fatalf("SET EX failed: %+v", got)
	}
	if got := sendCmd(t, r, w, "TTL", []byte("k")); got.Type != protocol.TypeInteger || got.Int <= 0 {
		t.Fatalf("expected positive TTL, got %+v", got)
	}
	if got := sendCmd(t, r, w, "PERSIST", []byte("k")); got.Int != 1 {
		t.Fatalf("expected PERSIST 1, got %+v", got)
	}
	// Exceeds 100-byte limit with noeviction.
	if got := sendCmd(t, r, w, "SET", []byte("big"), []byte(strings.Repeat("x", 100))); got.Type != protocol.TypeError || !strings.HasPrefix(got.Str, "OOM ") {
		t.Fatalf("expected OOM error over TCP, got %+v", got)
	}
}

func TestTCPServerFragmentedAndPipelined(t *testing.T) {
	srv, _, cancel, done := startTestTCPServer(t, nil)
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Fatalf("shutdown error: %v", err)
		}
	}()

	conn, r, _ := dialClient(t, srv.Addr())

	// Fragmented single command sent byte-by-byte.
	var frag bytes.Buffer
	fw := protocol.NewWriter(&frag)
	_ = fw.WriteCommand("ECHO", []byte("split"))
	_ = fw.Flush()
	for _, b := range frag.Bytes() {
		if _, err := conn.Write([]byte{b}); err != nil {
			t.Fatalf("fragment write: %v", err)
		}
		time.Sleep(1 * time.Millisecond)
	}
	if got, err := r.ReadValue(); err != nil || string(got.Bulk) != "split" {
		t.Fatalf("fragmented ECHO failed: got=%+v err=%v", got, err)
	}

	// Pipelined batch verifying strict response order.
	var pipe bytes.Buffer
	pw := protocol.NewWriter(&pipe)
	_ = pw.WriteCommand("SET", []byte("p"), []byte("10"))
	_ = pw.WriteCommand("INCR", []byte("p"))
	_ = pw.WriteCommand("INCR", []byte("p"))
	_ = pw.WriteCommand("GET", []byte("p"))
	_ = pw.Flush()

	if _, err := conn.Write(pipe.Bytes()); err != nil {
		t.Fatalf("pipeline write: %v", err)
	}

	r1, _ := r.ReadValue()
	r2, _ := r.ReadValue()
	r3, _ := r.ReadValue()
	r4, _ := r.ReadValue()
	if r1.Str != "OK" || r2.Int != 11 || r3.Int != 12 || string(r4.Bulk) != "12" {
		t.Fatalf("pipeline order mismatch: %+v %+v %+v %+v", r1, r2, r3, r4)
	}
}

func TestTCPServerConnectionLimitAndProtocolLimits(t *testing.T) {
	srv, _, cancel, done := startTestTCPServer(t, func(cfg *config.Config) {
		cfg.MaxConnections = 2
		cfg.MaxBulkBytes = 16
		cfg.MaxRequestBytes = 64
	})
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Fatalf("shutdown error: %v", err)
		}
	}()

	_, r1, w1 := dialClient(t, srv.Addr())
	_, r2, w2 := dialClient(t, srv.Addr())
	if got := sendCmd(t, r1, w1, "PING"); got.Str != "PONG" {
		t.Fatalf("client 1 PING failed: %+v", got)
	}
	if got := sendCmd(t, r2, w2, "PING"); got.Str != "PONG" {
		t.Fatalf("client 2 PING failed: %+v", got)
	}

	// Third connection should be rejected with max clients error.
	_, r3, _ := dialClient(t, srv.Addr())
	rej, err := r3.ReadValue()
	if err != nil || rej.Type != protocol.TypeError || !strings.Contains(rej.Str, "max number of clients") {
		t.Fatalf("expected max clients rejection, got val=%+v err=%v", rej, err)
	}
}

func TestTCPServerMalformedClosesClientOnly(t *testing.T) {
	srv, _, cancel, done := startTestTCPServer(t, func(cfg *config.Config) {
		cfg.MaxBulkBytes = 16
		cfg.MaxRequestBytes = 64
	})
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Fatalf("shutdown error: %v", err)
		}
	}()

	badConn, badR, _ := dialClient(t, srv.Addr())
	_, goodR, goodW := dialClient(t, srv.Addr())

	if _, err := badConn.Write([]byte("*1\r\n$999\r\n")); err != nil {
		t.Fatalf("write bad frame: %v", err)
	}
	errVal, err := badR.ReadValue()
	if err != nil || errVal.Type != protocol.TypeError || !strings.HasPrefix(errVal.Str, "ERR ") {
		t.Fatalf("expected protocol ERR, got val=%+v err=%v", errVal, err)
	}

	if got := sendCmd(t, goodR, goodW, "PING"); got.Str != "PONG" {
		t.Fatalf("healthy client affected by malformed peer: %+v", got)
	}
}

func TestTCPServerConcurrentClients(t *testing.T) {
	srv, _, cancel, done := startTestTCPServer(t, func(cfg *config.Config) {
		cfg.MaxConnections = 64
	})
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Fatalf("shutdown error: %v", err)
		}
	}()

	const clients = 16
	const iters = 50
	var wg sync.WaitGroup
	wg.Add(clients)
	for c := 0; c < clients; c++ {
		go func() {
			defer wg.Done()
			conn, err := net.DialTimeout("tcp", srv.Addr(), time.Second)
			if err != nil {
				t.Errorf("dial: %v", err)
				return
			}
			defer func() { _ = conn.Close() }()
			r := protocol.NewReader(conn, protocol.DefaultLimits())
			w := protocol.NewWriter(conn)
			for i := 0; i < iters; i++ {
				if err := w.WriteCommand("INCR", []byte("shared")); err != nil {
					t.Errorf("write: %v", err)
					return
				}
				if err := w.Flush(); err != nil {
					t.Errorf("flush: %v", err)
					return
				}
				val, err := r.ReadValue()
				if err != nil || val.Type != protocol.TypeInteger {
					t.Errorf("read INCR: val=%+v err=%v", val, err)
					return
				}
			}
		}()
	}
	wg.Wait()

	_, r, w := dialClient(t, srv.Addr())
	got := sendCmd(t, r, w, "GET", []byte("shared"))
	want := strconv.Itoa(clients * iters)
	if string(got.Bulk) != want {
		t.Fatalf("concurrent TCP INCR mismatch: got %q, want %q", got.Bulk, want)
	}
}

func BenchmarkTCPPing(b *testing.B) {
	cfg := config.DefaultConfig()
	cfg.Port = 0
	cfg.LogLevel = "error"
	logger, _ := config.NewLogger(cfg, &bytes.Buffer{})
	srv := NewTCPServer(cfg, logger, engine.NewEngine(storage.NewMemoryStore()))
	if err := srv.Start(context.Background()); err != nil {
		b.Fatalf("Start: %v", err)
	}
	defer func() { _ = srv.Stop(context.Background()) }()

	conn, err := net.Dial("tcp", srv.Addr())
	if err != nil {
		b.Fatalf("dial: %v", err)
	}
	defer func() { _ = conn.Close() }()
	r := protocol.NewReader(conn, protocol.DefaultLimits())
	w := protocol.NewWriter(conn)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = w.WriteCommand("PING")
		_ = w.Flush()
		_, _ = r.ReadValue()
	}
}

func BenchmarkTCPSetGet(b *testing.B) {
	cfg := config.DefaultConfig()
	cfg.Port = 0
	cfg.LogLevel = "error"
	logger, _ := config.NewLogger(cfg, &bytes.Buffer{})
	srv := NewTCPServer(cfg, logger, engine.NewEngine(storage.NewMemoryStore()))
	if err := srv.Start(context.Background()); err != nil {
		b.Fatalf("Start: %v", err)
	}
	defer func() { _ = srv.Stop(context.Background()) }()

	conn, err := net.Dial("tcp", srv.Addr())
	if err != nil {
		b.Fatalf("dial: %v", err)
	}
	defer func() { _ = conn.Close() }()
	r := protocol.NewReader(conn, protocol.DefaultLimits())
	w := protocol.NewWriter(conn)
	key := []byte("bench-key")
	val := []byte("bench-value")

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = w.WriteCommand("SET", key, val)
		_ = w.Flush()
		_, _ = r.ReadValue()
		_ = w.WriteCommand("GET", key)
		_ = w.Flush()
		_, _ = r.ReadValue()
	}
}
