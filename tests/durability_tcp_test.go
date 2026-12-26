package tests

import (
	"bytes"
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"cachex/internal/config"
	"cachex/internal/engine"
	"cachex/internal/persistence"
	"cachex/internal/protocol"
	"cachex/internal/server"
	"cachex/internal/storage"
)

func TestDurabilityFailurePreventsSilentTCPAck(t *testing.T) {
	dir := t.TempDir()
	cfg := config.DefaultConfig()
	cfg.Port = 0
	cfg.LogLevel = "error"
	logger, _ := config.NewLogger(cfg, &bytes.Buffer{})

	store := storage.NewMemoryStore()
	mgr := persistence.NewManager(store, persistence.Options{
		DataDir:    dir,
		AOFEnabled: true,
		AOFFsync:   persistence.FsyncAlways,
		Logger:     logger,
	})
	if err := mgr.Start(context.Background()); err != nil {
		t.Fatalf("mgr.Start: %v", err)
	}
	defer func() { _ = mgr.Stop(context.Background()) }()

	eng := engine.NewEngine(store)
	srv := server.NewTCPServer(cfg, logger, eng)
	var failErr error
	srv.SetDurabilityCheck(func() error {
		if failErr != nil {
			return failErr
		}
		return mgr.LastError()
	})
	if err := srv.Start(context.Background()); err != nil {
		t.Fatalf("srv.Start: %v", err)
	}
	defer func() { _ = srv.Stop(context.Background()) }()

	conn, err := net.DialTimeout("tcp", srv.Addr(), time.Second)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = conn.Close() }()
	r := protocol.NewReader(conn, protocol.DefaultLimits())
	w := protocol.NewWriter(conn)

	_ = w.WriteCommand("SET", []byte("ok"), []byte("1"))
	_ = w.Flush()
	if val, err := r.ReadValue(); err != nil || val.Str != "OK" {
		t.Fatalf("expected OK on healthy write, got val=%+v err=%v", val, err)
	}

	failErr = errors.New("disk fsync failed")
	_ = w.WriteCommand("SET", []byte("fail"), []byte("2"))
	_ = w.Flush()
	val, err := r.ReadValue()
	if err != nil {
		t.Fatalf("ReadValue: %v", err)
	}
	if val.Type != protocol.TypeError || !strings.Contains(val.Str, "persistence error") {
		t.Fatalf("expected persistence error instead of silent OK, got %+v", val)
	}

	// Reads remain allowed while mutations are rejected before mutating memory.
	_ = w.WriteCommand("GET", []byte("ok"))
	_ = w.Flush()
	if val, err := r.ReadValue(); err != nil || val.Type != protocol.TypeBulkString || string(val.Bulk) != "1" {
		t.Fatalf("expected read of existing key to succeed after latched error, got val=%+v err=%v", val, err)
	}
	_ = w.WriteCommand("GET", []byte("fail"))
	_ = w.Flush()
	if val, err := r.ReadValue(); err != nil || !val.Null {
		t.Fatalf("rejected mutation must not have mutated memory, got val=%+v err=%v", val, err)
	}
}
