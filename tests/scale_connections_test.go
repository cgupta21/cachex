package tests

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"cachex/internal/config"
	"cachex/internal/engine"
	"cachex/internal/protocol"
	"cachex/internal/server"
	"cachex/internal/storage"
)

// TestThousandConcurrentConnectionsAndCleanup opens 1,000 simultaneous TCP
// connections, executes PING + SET + GET on each, closes all clients, and
// verifies zero leaks in ActiveConnections().
func TestThousandConcurrentConnectionsAndCleanup(t *testing.T) {
	const numClients = 1000

	store := storage.NewMemoryStore()
	eng := engine.NewEngine(store)
	cfg := config.DefaultConfig()
	cfg.Host = "127.0.0.1"
	cfg.Port = 0
	cfg.MaxConnections = 1024
	cfg.ReadTimeout = config.Duration{Duration: 15 * time.Second}
	cfg.WriteTimeout = config.Duration{Duration: 15 * time.Second}

	srv := server.NewTCPServer(cfg, nil, eng)
	if err := srv.Start(context.Background()); err != nil {
		t.Fatalf("start server: %v", err)
	}
	defer func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Stop(stopCtx)
	}()

	addr := srv.Addr()
	startGate := make(chan struct{})
	var (
		wg       sync.WaitGroup
		ready    atomic.Int64
		okCount  atomic.Int64
		errCount atomic.Int64
	)

	conns := make([]net.Conn, numClients)
	for i := 0; i < numClients; i++ {
		c, err := net.DialTimeout("tcp", addr, 5*time.Second)
		if err != nil {
			t.Fatalf("dial client %d failed: %v", i, err)
		}
		conns[i] = c
	}

	for i := 0; i < numClients; i++ {
		wg.Add(1)
		go func(id int, conn net.Conn) {
			defer wg.Done()
			defer func() { _ = conn.Close() }()

			w := protocol.NewWriter(conn)
			r := protocol.NewReader(bufio.NewReaderSize(conn, 256), protocol.DefaultLimits())

			ready.Add(1)
			<-startGate

			key := fmt.Sprintf("c1k:%d", id)
			val := fmt.Sprintf("v:%d", id)
			cmds := [][]string{
				{"PING"},
				{"SET", key, val},
				{"GET", key},
			}
			for ci, cmd := range cmds {
				arr := make([]protocol.Value, len(cmd))
				for j, arg := range cmd {
					arr[j] = protocol.BulkString([]byte(arg))
				}
				if err := w.WriteValue(protocol.Array(arr)); err != nil {
					errCount.Add(1)
					return
				}
				if err := w.Flush(); err != nil {
					errCount.Add(1)
					return
				}
				resp, err := r.ReadValue()
				if err != nil {
					errCount.Add(1)
					return
				}
				if ci == 2 && string(resp.Bulk) != val {
					errCount.Add(1)
					return
				}
			}
			okCount.Add(1)
		}(i, conns[i])
	}

	// Wait until all 1,000 goroutines are ready and release them simultaneously.
	deadline := time.Now().Add(5 * time.Second)
	for ready.Load() < numClients && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	t0 := time.Now()
	close(startGate)
	wg.Wait()
	elapsed := time.Since(t0)

	if okCount.Load() != numClients || errCount.Load() != 0 {
		t.Fatalf("expected %d/1000 clients to succeed with 0 errors, got ok=%d err=%d", numClients, okCount.Load(), errCount.Load())
	}

	// Verify bounded cleanup returns ActiveConnections to 0.
	cleanupDeadline := time.Now().Add(5 * time.Second)
	for srv.ActiveConnections() != 0 && time.Now().Before(cleanupDeadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if active := srv.ActiveConnections(); active != 0 {
		t.Fatalf("connection leak detected: ActiveConnections()=%d after all clients closed", active)
	}
	t.Logf("1000 concurrent connections completed PING+SET+GET in %s; ActiveConnections=0; dbsize=%d", elapsed, store.Size())
}
