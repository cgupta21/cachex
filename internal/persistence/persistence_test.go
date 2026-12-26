package persistence

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"cachex/internal/engine"
	"cachex/internal/eviction"
	"cachex/internal/storage"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func TestSnapshotAllTypesTTLAndCorruption(t *testing.T) {
	dir := t.TempDir()
	snapPath := filepath.Join(dir, SnapshotFileName)
	clk := newFakeClock()

	store := storage.NewMemoryStoreWithOptions(storage.StoreOptions{Clock: clk.Now})
	store.Set("str", storage.StringEntry([]byte("val\x00\xff\r\n")))
	store.SetExpire("str", clk.Now().Add(30*time.Second))

	store.Set("expired", storage.StringEntry([]byte("gone")))
	store.SetExpire("expired", clk.Now().Add(2*time.Second))

	l := storage.NewList()
	l.PushBack([]byte("a"))
	l.PushBack([]byte("b\x00"))
	store.Set("lst", storage.ListEntry(l))

	h := storage.NewHash()
	h.Set("f1", []byte("v1"))
	store.Set("hsh", storage.HashEntry(h))

	s := storage.NewSet()
	s.Add("m1")
	s.Add("m2")
	store.Set("set", storage.SetEntry(s))

	z := storage.NewZSet()
	_, _ = z.Add("alice", 1.5)
	_, _ = z.Add("bob", 2.5)
	store.Set("zst", storage.ZSetEntryVal(z))

	snap := store.ExportSnapshot()
	if err := SaveSnapshot(snapPath, snap, DefaultMaxRecordBytes); err != nil {
		t.Fatalf("SaveSnapshot: %v", err)
	}

	// Advance clock so "expired" is past TTL and must NOT be resurrected.
	clk.Advance(5 * time.Second)
	loaded, err := LoadSnapshot(snapPath, DefaultMaxRecordBytes)
	if err != nil {
		t.Fatalf("LoadSnapshot: %v", err)
	}

	dst := storage.NewMemoryStoreWithOptions(storage.StoreOptions{Clock: clk.Now})
	dst.RestoreSnapshot(loaded)

	if _, ok := dst.Get("expired"); ok {
		t.Fatal("expired key was resurrected from snapshot")
	}
	if got, ok := dst.Get("str"); !ok || !bytes.Equal(got.Data, []byte("val\x00\xff\r\n")) {
		t.Fatalf("string round-trip failed: ok=%v data=%x", ok, got.Data)
	}
	if rem, hasExp, exists := dst.TTL("str"); !exists || !hasExp || rem != 25*time.Second {
		t.Fatalf("TTL not preserved: rem=%s hasExp=%v exists=%v", rem, hasExp, exists)
	}
	if dst.Type("lst") != storage.TypeList || dst.Type("hsh") != storage.TypeHash || dst.Type("set") != storage.TypeSet || dst.Type("zst") != storage.TypeZSet {
		t.Fatal("not all data types restored")
	}

	// Flip a byte in the snapshot body to verify CRC rejection.
	raw, _ := os.ReadFile(snapPath)
	raw[10] ^= 0xff
	corruptPath := filepath.Join(dir, "corrupt.snap")
	_ = os.WriteFile(corruptPath, raw, 0o600)
	if _, err := LoadSnapshot(corruptPath, DefaultMaxRecordBytes); !errors.Is(err, ErrCorruptSnapshot) {
		t.Fatalf("expected ErrCorruptSnapshot, got %v", err)
	}
}

func TestAOFPoliciesReplayCompactionAndDeduplication(t *testing.T) {
	for _, policy := range []FsyncPolicy{FsyncAlways, FsyncEverySec, FsyncNo} {
		t.Run(string(policy), func(t *testing.T) {
			dir := t.TempDir()
			clk := newFakeClock()
			store := storage.NewMemoryStoreWithOptions(storage.StoreOptions{Clock: clk.Now})
			mgr := NewManager(store, Options{
				DataDir:         dir,
				AOFEnabled:      true,
				AOFFsync:        policy,
				SnapshotEnabled: true,
			})
			if err := mgr.Start(context.Background()); err != nil {
				t.Fatalf("Start: %v", err)
			}

			store.Set("a", storage.StringEntry([]byte("1")))
			store.Set("b", storage.StringEntry([]byte("2")))
			if err := mgr.Save(); err != nil {
				t.Fatalf("Save: %v", err)
			}
			// Mutate after snapshot; replay must apply only seq > snapSeq.
			store.Set("a", storage.StringEntry([]byte("1-new")))
			store.Delete("b")
			store.Set("c", storage.StringEntry([]byte("3")))

			if err := mgr.CompactAOF(); err != nil {
				t.Fatalf("CompactAOF: %v", err)
			}
			if err := mgr.Stop(context.Background()); err != nil {
				t.Fatalf("Stop: %v", err)
			}

			// Recover into fresh store.
			recStore := storage.NewMemoryStoreWithOptions(storage.StoreOptions{Clock: clk.Now})
			recMgr := NewManager(recStore, Options{
				DataDir:         dir,
				AOFEnabled:      true,
				AOFFsync:        policy,
				SnapshotEnabled: true,
			})
			if err := recMgr.Recover(); err != nil {
				t.Fatalf("Recover: %v", err)
			}
			if v, ok := recStore.Get("a"); !ok || string(v.Data) != "1-new" {
				t.Fatalf("unexpected recovered a: ok=%v val=%q", ok, v.Data)
			}
			if _, ok := recStore.Get("b"); ok {
				t.Fatal("deleted key b reappeared after recovery")
			}
			if v, ok := recStore.Get("c"); !ok || string(v.Data) != "3" {
				t.Fatalf("unexpected recovered c: ok=%v val=%q", ok, v.Data)
			}
		})
	}
}

func TestAOFTruncatedTailAndMidFileCorruption(t *testing.T) {
	dir := t.TempDir()
	aofPath := filepath.Join(dir, AOFFileName)

	w, err := OpenAOFWriter(aofPath, FsyncAlways, DefaultMaxRecordBytes)
	if err != nil {
		t.Fatalf("OpenAOFWriter: %v", err)
	}
	_ = w.Append(storage.Mutation{Seq: 1, Op: storage.MutationSet, Key: "k1", Entry: storage.StringEntry([]byte("v1"))})
	_ = w.Append(storage.Mutation{Seq: 2, Op: storage.MutationSet, Key: "k2", Entry: storage.StringEntry([]byte("v2"))})
	_ = w.Close()

	// Append partial trailing bytes simulating sudden crash mid-write.
	f, _ := os.OpenFile(aofPath, os.O_WRONLY|os.O_APPEND, 0o600)
	_, _ = f.Write([]byte{0x10, 0x00, 0x00, 0x00, 0xaa, 0xbb})
	_ = f.Close()

	res, err := ReplayAOF(aofPath, DefaultMaxRecordBytes, true)
	if err != nil {
		t.Fatalf("ReplayAOF truncated tail: %v", err)
	}
	if !res.Truncated || len(res.Records) != 2 {
		t.Fatalf("expected truncated=true and 2 valid records, got truncated=%v len=%d", res.Truncated, len(res.Records))
	}

	// Corrupt a byte in the middle of the first record; must fail safely.
	raw, _ := os.ReadFile(aofPath)
	raw[20] ^= 0xff
	_ = os.WriteFile(aofPath, raw, 0o600)
	if _, err := ReplayAOF(aofPath, DefaultMaxRecordBytes, true); !errors.Is(err, ErrCorruptAOF) {
		t.Fatalf("expected ErrCorruptAOF on mid-file corruption, got %v", err)
	}
}

func TestAOFEvictionAndCrashRecoveryWithoutStop(t *testing.T) {
	dir := t.TempDir()
	entrySize := storage.EstimateEntryMemory("k1", storage.StringEntry([]byte("val")), false)
	store := storage.NewMemoryStoreWithOptions(storage.StoreOptions{
		MaxMemoryBytes: entrySize * 2,
		Policy:         eviction.PolicyAllKeysLRU,
	})
	mgr := NewManager(store, Options{
		DataDir:    dir,
		AOFEnabled: true,
		AOFFsync:   FsyncAlways,
	})
	if err := mgr.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}

	store.Set("k1", storage.StringEntry([]byte("val")))
	store.Set("k2", storage.StringEntry([]byte("val")))
	_, _ = store.Get("k1") // k2 is LRU
	store.Set("k3", storage.StringEntry([]byte("val")))

	// Simulate abrupt crash: do NOT call mgr.Stop(); close fd directly.
	mgr.mu.Lock()
	if mgr.aof != nil && mgr.aof.file != nil {
		_ = mgr.aof.file.Close()
	}
	store.SetMutationHook(nil)
	mgr.mu.Unlock()

	recStore := storage.NewMemoryStore()
	recMgr := NewManager(recStore, Options{
		DataDir:    dir,
		AOFEnabled: true,
		AOFFsync:   FsyncAlways,
	})
	if err := recMgr.Recover(); err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if _, ok := recStore.Get("k2"); ok {
		t.Fatal("evicted key k2 reappeared after AOF crash recovery")
	}
	if _, ok := recStore.Get("k1"); !ok {
		t.Fatal("missing k1 after crash recovery")
	}
	if _, ok := recStore.Get("k3"); !ok {
		t.Fatal("missing k3 after crash recovery")
	}
}

func TestPersistenceCommandsAndConcurrentBGSave(t *testing.T) {
	dir := t.TempDir()
	store := storage.NewMemoryStore()
	mgr := NewManager(store, Options{
		DataDir:         dir,
		SnapshotEnabled: true,
		AOFEnabled:      true,
		AOFFsync:        FsyncNo,
	})
	if err := mgr.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = mgr.Stop(context.Background()) }()

	eng := engine.NewEngine(store)
	if err := engine.RegisterPersistenceCommands(eng.Registry(), mgr); err != nil {
		t.Fatalf("RegisterPersistenceCommands: %v", err)
	}

	var wg sync.WaitGroup
	wg.Add(4)
	for g := 0; g < 4; g++ {
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				_, _ = eng.Execute("SET", [][]byte{[]byte(fmt.Sprintf("k-%d-%d", id, i)), []byte("v")})
			}
		}(g)
	}
	if _, err := eng.Execute("BGSAVE", nil); err != nil {
		t.Fatalf("BGSAVE failed: %v", err)
	}
	wg.Wait()

	if res, err := eng.Execute("SAVE", nil); err != nil || res.Str != "OK" {
		t.Fatalf("SAVE failed: res=%+v err=%v", res, err)
	}
	if res, err := eng.Execute("LASTSAVE", nil); err != nil || res.Int <= 0 {
		t.Fatalf("expected positive LASTSAVE timestamp, got res=%+v err=%v", res, err)
	}
}

func TestAOFRecordLimitAndDiskError(t *testing.T) {
	dir := t.TempDir()
	aofPath := filepath.Join(dir, "small.aof")
	w, err := OpenAOFWriter(aofPath, FsyncNo, 16)
	if err != nil {
		t.Fatalf("OpenAOFWriter: %v", err)
	}
	defer func() { _ = w.Close() }()

	if err := w.Append(storage.Mutation{Seq: 1, Op: storage.MutationSet, Key: "k", Entry: storage.StringEntry(make([]byte, 100))}); !errors.Is(err, ErrRecordTooLarge) {
		t.Fatalf("expected ErrRecordTooLarge, got %v", err)
	}

	// Saving snapshot to a directory path fails cleanly.
	if err := SaveSnapshot(dir, storage.SnapshotData{}, DefaultMaxRecordBytes); err == nil {
		t.Fatal("expected error when saving snapshot onto a directory path")
	}
}

func FuzzReplayAOF(f *testing.F) {
	var valid bytes.Buffer
	_ = writeAOFHeader(&valid)
	frame, _ := encodeAOFRecord(storage.Mutation{Seq: 1, Op: storage.MutationSet, Key: "k", Entry: storage.StringEntry([]byte("v"))}, DefaultMaxRecordBytes)
	valid.Write(frame)
	f.Add(valid.Bytes())
	f.Add([]byte("CXAOF\x00\x00\x00\x01\x00\x00\x00"))

	f.Fuzz(func(t *testing.T, data []byte) {
		p := filepath.Join(t.TempDir(), "fuzz.aof")
		_ = os.WriteFile(p, data, 0o600)
		_, _ = ReplayAOF(p, 4096, true)
	})
}

func BenchmarkAOFSyncNo(b *testing.B) {
	p := filepath.Join(b.TempDir(), "bench.aof")
	w, err := OpenAOFWriter(p, FsyncNo, DefaultMaxRecordBytes)
	if err != nil {
		b.Fatalf("OpenAOFWriter: %v", err)
	}
	defer func() { _ = w.Close() }()
	m := storage.Mutation{Seq: 1, Op: storage.MutationSet, Key: "k", Entry: storage.StringEntry([]byte("value"))}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		m.Seq = uint64(i + 1)
		_ = w.Append(m)
	}
}

func BenchmarkSnapshotSaveLoad(b *testing.B) {
	p := filepath.Join(b.TempDir(), "bench.snap")
	store := storage.NewMemoryStore()
	for i := 0; i < 100; i++ {
		store.Set(fmt.Sprintf("k-%d", i), storage.StringEntry([]byte("value-payload")))
	}
	snap := store.ExportSnapshot()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = SaveSnapshot(p, snap, DefaultMaxRecordBytes)
		_, _ = LoadSnapshot(p, DefaultMaxRecordBytes)
	}
}
