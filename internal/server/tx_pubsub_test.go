package server

import (
	"bytes"
	"strings"
	"sync"
	"testing"
	"time"

	"cachex/internal/config"
	"cachex/internal/protocol"
)

func TestTCPTransactionsAndErrors(t *testing.T) {
	srv, _, cancel, done := startTestTCPServer(t, nil)
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Fatalf("shutdown error: %v", err)
		}
	}()

	_, r, w := dialClient(t, srv.Addr())

	// EXEC / DISCARD outside MULTI.
	if got := sendCmd(t, r, w, "EXEC"); got.Type != protocol.TypeError || !strings.Contains(got.Str, "without MULTI") {
		t.Fatalf("expected EXEC without MULTI error, got %+v", got)
	}
	if got := sendCmd(t, r, w, "DISCARD"); got.Type != protocol.TypeError || !strings.Contains(got.Str, "without MULTI") {
		t.Fatalf("expected DISCARD without MULTI error, got %+v", got)
	}

	// Happy path transaction.
	if got := sendCmd(t, r, w, "MULTI"); got.Str != "OK" {
		t.Fatalf("MULTI failed: %+v", got)
	}
	if got := sendCmd(t, r, w, "SET", []byte("a"), []byte("10")); got.Str != "QUEUED" {
		t.Fatalf("SET in MULTI failed: %+v", got)
	}
	if got := sendCmd(t, r, w, "INCR", []byte("a")); got.Str != "QUEUED" {
		t.Fatalf("INCR in MULTI failed: %+v", got)
	}
	if got := sendCmd(t, r, w, "GET", []byte("a")); got.Str != "QUEUED" {
		t.Fatalf("GET in MULTI failed: %+v", got)
	}
	res := sendCmd(t, r, w, "EXEC")
	if res.Type != protocol.TypeArray || len(res.Array) != 3 || res.Array[1].Int != 11 || string(res.Array[2].Bulk) != "11" {
		t.Fatalf("unexpected EXEC result: %+v", res)
	}

	// Queue-time error aborts EXEC with EXECABORT.
	sendCmd(t, r, w, "MULTI")
	sendCmd(t, r, w, "SET", []byte("should_not_apply"), []byte("1"))
	if got := sendCmd(t, r, w, "NOPE"); got.Type != protocol.TypeError {
		t.Fatalf("expected queue-time error for unknown command, got %+v", got)
	}
	if got := sendCmd(t, r, w, "EXEC"); got.Type != protocol.TypeError || !strings.HasPrefix(got.Str, "EXECABORT") {
		t.Fatalf("expected EXECABORT, got %+v", got)
	}
	if got := sendCmd(t, r, w, "GET", []byte("should_not_apply")); !got.Null {
		t.Fatalf("aborted tx applied write: %+v", got)
	}

	// Runtime error inside EXEC does NOT abort other commands.
	sendCmd(t, r, w, "SET", []byte("txt"), []byte("hello"))
	sendCmd(t, r, w, "MULTI")
	sendCmd(t, r, w, "INCR", []byte("txt"))
	sendCmd(t, r, w, "SET", []byte("after"), []byte("yes"))
	res = sendCmd(t, r, w, "EXEC")
	if len(res.Array) != 2 || res.Array[0].Type != protocol.TypeError || res.Array[1].Str != "OK" {
		t.Fatalf("unexpected EXEC runtime error handling: %+v", res)
	}

	// DISCARD clears queue.
	sendCmd(t, r, w, "MULTI")
	sendCmd(t, r, w, "SET", []byte("discarded"), []byte("1"))
	if got := sendCmd(t, r, w, "DISCARD"); got.Str != "OK" {
		t.Fatalf("DISCARD failed: %+v", got)
	}
	if got := sendCmd(t, r, w, "GET", []byte("discarded")); !got.Null {
		t.Fatalf("DISCARDed command executed: %+v", got)
	}
}

func TestTCPWatchInvalidation(t *testing.T) {
	srv, _, cancel, done := startTestTCPServer(t, func(cfg *config.Config) {
		cfg.MaxMemoryBytes = 1000
	})
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Fatalf("shutdown error: %v", err)
		}
	}()

	_, r1, w1 := dialClient(t, srv.Addr())
	_, r2, w2 := dialClient(t, srv.Addr())

	// Mutation by another client aborts EXEC.
	sendCmd(t, r1, w1, "WATCH", []byte("wk"))
	sendCmd(t, r2, w2, "SET", []byte("wk"), []byte("changed"))
	sendCmd(t, r1, w1, "MULTI")
	sendCmd(t, r1, w1, "SET", []byte("wk"), []byte("mine"))
	if got := sendCmd(t, r1, w1, "EXEC"); got.Type != protocol.TypeArray || !got.Null {
		t.Fatalf("expected null array on WATCH mutation conflict, got %+v", got)
	}

	// UNWATCH allows EXEC to succeed even after modification.
	sendCmd(t, r1, w1, "WATCH", []byte("wk"))
	sendCmd(t, r1, w1, "UNWATCH")
	sendCmd(t, r2, w2, "SET", []byte("wk"), []byte("v2"))
	sendCmd(t, r1, w1, "MULTI")
	sendCmd(t, r1, w1, "SET", []byte("wk"), []byte("v3"))
	if got := sendCmd(t, r1, w1, "EXEC"); got.Null || len(got.Array) != 1 || got.Array[0].Str != "OK" {
		t.Fatalf("expected EXEC to succeed after UNWATCH, got %+v", got)
	}

	// FLUSHDB aborts EXEC.
	sendCmd(t, r1, w1, "WATCH", []byte("wk"))
	sendCmd(t, r2, w2, "FLUSHDB")
	sendCmd(t, r1, w1, "MULTI")
	sendCmd(t, r1, w1, "SET", []byte("wk"), []byte("after_flush"))
	if got := sendCmd(t, r1, w1, "EXEC"); !got.Null {
		t.Fatalf("expected null array on WATCH + FLUSHDB, got %+v", got)
	}

	// DELETE aborts EXEC.
	sendCmd(t, r2, w2, "SET", []byte("dk"), []byte("1"))
	sendCmd(t, r1, w1, "WATCH", []byte("dk"))
	sendCmd(t, r2, w2, "DEL", []byte("dk"))
	sendCmd(t, r1, w1, "MULTI")
	sendCmd(t, r1, w1, "SET", []byte("dk"), []byte("2"))
	if got := sendCmd(t, r1, w1, "EXEC"); !got.Null {
		t.Fatalf("expected null array on WATCH + DEL, got %+v", got)
	}
}

func TestTCPTransactionAtomicityUnderConcurrency(t *testing.T) {
	srv, _, cancel, done := startTestTCPServer(t, nil)
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Fatalf("shutdown error: %v", err)
		}
	}()

	_, r0, w0 := dialClient(t, srv.Addr())
	sendCmd(t, r0, w0, "MSET", []byte("x"), []byte("0"), []byte("y"), []byte("0"))

	stop := make(chan struct{})
	var rwg sync.WaitGroup
	rwg.Add(2)
	for i := 0; i < 2; i++ {
		go func() {
			defer rwg.Done()
			_, r, w := dialClient(t, srv.Addr())
			for {
				select {
				case <-stop:
					return
				default:
					res := sendCmd(t, r, w, "MGET", []byte("x"), []byte("y"))
					if !bytes.Equal(res.Array[0].Bulk, res.Array[1].Bulk) {
						t.Errorf("torn transaction read detected: x=%q y=%q", res.Array[0].Bulk, res.Array[1].Bulk)
						return
					}
				}
			}
		}()
	}

	var wwg sync.WaitGroup
	wwg.Add(4)
	for g := 0; g < 4; g++ {
		go func(id int) {
			defer wwg.Done()
			_, r, w := dialClient(t, srv.Addr())
			for i := 0; i < 25; i++ {
				val := []byte(strings.Repeat("a", id+1) + string(rune('0'+i%10)))
				sendCmd(t, r, w, "MULTI")
				sendCmd(t, r, w, "SET", []byte("x"), val)
				sendCmd(t, r, w, "SET", []byte("y"), val)
				sendCmd(t, r, w, "EXEC")
			}
		}(g)
	}
	wwg.Wait()
	close(stop)
	rwg.Wait()
}

func TestTCPPubSubEndToEnd(t *testing.T) {
	srv, _, cancel, done := startTestTCPServer(t, nil)
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Fatalf("shutdown error: %v", err)
		}
	}()

	subConn, subR, subW := dialClient(t, srv.Addr())
	_, pubR, pubW := dialClient(t, srv.Addr())

	// Subscribe to channel and pattern.
	if got := sendCmd(t, subR, subW, "SUBSCRIBE", []byte("news")); got.Type != protocol.TypeArray || string(got.Array[0].Bulk) != "subscribe" || got.Array[2].Int != 1 {
		t.Fatalf("SUBSCRIBE failed: %+v", got)
	}
	if got := sendCmd(t, subR, subW, "PSUBSCRIBE", []byte("news*")); got.Type != protocol.TypeArray || string(got.Array[0].Bulk) != "psubscribe" || got.Array[2].Int != 2 {
		t.Fatalf("PSUBSCRIBE failed: %+v", got)
	}

	// Non-Pub/Sub commands rejected while subscribed.
	if got := sendCmd(t, subR, subW, "SET", []byte("x"), []byte("1")); got.Type != protocol.TypeError || !strings.Contains(got.Str, "only (P)SUBSCRIBE") {
		t.Fatalf("expected pubsub mode restriction error, got %+v", got)
	}

	// Admin introspection.
	if got := sendCmd(t, pubR, pubW, "PUBSUB", []byte("NUMPAT")); got.Int != 1 {
		t.Fatalf("expected NUMPAT 1, got %+v", got)
	}

	// Publish binary-safe payload.
	payload := []byte("hello\x00world\xff")
	if got := sendCmd(t, pubR, pubW, "PUBLISH", []byte("news"), payload); got.Int != 2 {
		t.Fatalf("expected PUBLISH receivers 2, got %+v", got)
	}

	// Read both async messages.
	_ = subConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	m1, err := subR.ReadValue()
	if err != nil {
		t.Fatalf("read pubsub msg 1: %v", err)
	}
	m2, err := subR.ReadValue()
	if err != nil {
		t.Fatalf("read pubsub msg 2: %v", err)
	}
	if m1.Type != protocol.TypeArray || m2.Type != protocol.TypeArray {
		t.Fatalf("unexpected pubsub frames: %+v %+v", m1, m2)
	}

	// Close subscriber and confirm automatic cleanup.
	_ = subConn.Close()
	deadline := time.Now().Add(time.Second)
	for srv.Broker().NumPat() != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if srv.Broker().NumPat() != 0 {
		t.Fatal("expected broker cleanup after subscriber disconnect")
	}
}
