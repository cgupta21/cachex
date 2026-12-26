package persistence

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"cachex/internal/storage"
)

func TestStandaloneAOFCompactionPreservesAllKeys(t *testing.T) {
	dir := t.TempDir()
	store := storage.NewMemoryStore()
	mgr := NewManager(store, Options{
		DataDir:         dir,
		AOFEnabled:      true,
		AOFFsync:        FsyncAlways,
		SnapshotEnabled: false,
	})
	if err := mgr.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}

	store.Set("k1", storage.StringEntry([]byte("v1")))
	store.Set("k2", storage.StringEntry([]byte("v2")))
	store.Set("k3", storage.StringEntry([]byte("v3")))
	store.Delete("k2")
	store.Set("k1", storage.StringEntry([]byte("v1-updated")))

	if err := mgr.CompactAOF(); err != nil {
		t.Fatalf("CompactAOF standalone: %v", err)
	}
	if err := mgr.Stop(context.Background()); err != nil {
		t.Fatalf("Stop: %v", err)
	}

	recStore := storage.NewMemoryStore()
	recMgr := NewManager(recStore, Options{
		DataDir:         dir,
		AOFEnabled:      true,
		AOFFsync:        FsyncAlways,
		SnapshotEnabled: false,
	})
	if err := recMgr.Recover(); err != nil {
		t.Fatalf("Recover: %v", err)
	}

	if v, ok := recStore.Get("k1"); !ok || string(v.Data) != "v1-updated" {
		t.Fatalf("expected k1=v1-updated, got ok=%v val=%q", ok, v.Data)
	}
	if _, ok := recStore.Get("k2"); ok {
		t.Fatal("deleted key k2 reappeared after standalone compaction")
	}
	if v, ok := recStore.Get("k3"); !ok || string(v.Data) != "v3" {
		t.Fatalf("expected k3=v3, got ok=%v val=%q", ok, v.Data)
	}
}

func TestAtomicBatchReplayAndTruncatedBatch(t *testing.T) {
	dir := t.TempDir()
	aofPath := filepath.Join(dir, AOFFileName)

	w, err := OpenAOFWriter(aofPath, FsyncAlways, DefaultMaxRecordBytes)
	if err != nil {
		t.Fatalf("OpenAOFWriter: %v", err)
	}
	batch := storage.Mutation{
		Seq: 1,
		Op:  storage.MutationBatch,
		Batch: []storage.Mutation{
			{Op: storage.MutationSet, Key: "x", Entry: storage.StringEntry([]byte("100"))},
			{Op: storage.MutationSet, Key: "y", Entry: storage.StringEntry([]byte("100"))},
		},
	}
	if err := w.Append(batch); err != nil {
		t.Fatalf("Append batch: %v", err)
	}
	_ = w.Close()

	// Append a truncated second batch (must be discarded atomically).
	frame, err := encodeAOFRecord(storage.Mutation{
		Seq: 2,
		Op:  storage.MutationBatch,
		Batch: []storage.Mutation{
			{Op: storage.MutationSet, Key: "x", Entry: storage.StringEntry([]byte("999"))},
			{Op: storage.MutationSet, Key: "y", Entry: storage.StringEntry([]byte("999"))},
		},
	}, DefaultMaxRecordBytes)
	if err != nil {
		t.Fatalf("encodeAOFRecord: %v", err)
	}
	f, _ := os.OpenFile(aofPath, os.O_WRONLY|os.O_APPEND, 0o600)
	_, _ = f.Write(frame[:len(frame)/2])
	_ = f.Close()

	res, err := ReplayAOF(aofPath, DefaultMaxRecordBytes, true)
	if err != nil {
		t.Fatalf("ReplayAOF: %v", err)
	}
	if !res.Truncated || len(res.Records) != 1 {
		t.Fatalf("expected truncated=true and 1 batch record, got truncated=%v len=%d", res.Truncated, len(res.Records))
	}

	store := storage.NewMemoryStore()
	for _, r := range res.Records {
		store.ApplyReplayMutation(r)
	}
	vx, _ := store.Get("x")
	vy, _ := store.Get("y")
	if string(vx.Data) != "100" || string(vy.Data) != "100" {
		t.Fatalf("atomic batch recovery failed: x=%q y=%q", vx.Data, vy.Data)
	}
}

func TestFailedFsyncAndFailedRename(t *testing.T) {
	dir := t.TempDir()
	aofPath := filepath.Join(dir, AOFFileName)
	w, err := OpenAOFWriter(aofPath, FsyncAlways, DefaultMaxRecordBytes)
	if err != nil {
		t.Fatalf("OpenAOFWriter: %v", err)
	}
	defer func() { _ = w.Close() }()

	// Inject fsync failure.
	injectedFsync := errors.New("simulated fsync failure")
	w.syncFn = func(*os.File) error { return injectedFsync }
	if err := w.Append(storage.Mutation{Seq: 1, Op: storage.MutationSet, Key: "k", Entry: storage.StringEntry([]byte("v"))}); !errors.Is(err, injectedFsync) {
		t.Fatalf("expected injected fsync error, got %v", err)
	}
	w.syncFn = func(f *os.File) error { return f.Sync() }

	// Inject rename failure during compaction; original AOF must stay intact.
	injectedRename := errors.New("simulated rename failure")
	w.renameFn = func(string, string) error { return injectedRename }
	if err := w.Compact(storage.SnapshotData{Sequence: 1}); !errors.Is(err, injectedRename) {
		t.Fatalf("expected injected rename error, got %v", err)
	}
	w.renameFn = os.Rename

	// Verify snapshot atomic write cleans up temp file on rename failure.
	snapPath := filepath.Join(dir, "fail.snap")
	err = writeFileAtomicWith(snapPath, []byte("test"), func(*os.File) error { return nil }, func(string, string) error { return injectedRename })
	if !errors.Is(err, injectedRename) {
		t.Fatalf("expected injected snapshot rename error, got %v", err)
	}
	if _, statErr := os.Stat(snapPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("failed atomic rename should not create target file")
	}
	matches, _ := filepath.Glob(snapPath + ".tmp.*")
	if len(matches) != 0 {
		t.Fatalf("expected temp files cleaned up, found %v", matches)
	}
}

func TestConcurrentWritesDuringCompaction(t *testing.T) {
	dir := t.TempDir()
	store := storage.NewMemoryStore()
	mgr := NewManager(store, Options{
		DataDir:         dir,
		AOFEnabled:      true,
		AOFFsync:        FsyncNo,
		SnapshotEnabled: true,
	})
	if err := mgr.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}

	const total = 100
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < total; i++ {
			store.Set(fmt.Sprintf("k-%d", i), storage.StringEntry([]byte(fmt.Sprintf("v-%d", i))))
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 10; i++ {
			_ = mgr.CompactAOF()
		}
	}()
	wg.Wait()
	if err := mgr.Stop(context.Background()); err != nil {
		t.Fatalf("Stop: %v", err)
	}

	recStore := storage.NewMemoryStore()
	recMgr := NewManager(recStore, Options{
		DataDir:         dir,
		AOFEnabled:      true,
		AOFFsync:        FsyncNo,
		SnapshotEnabled: true,
	})
	if err := recMgr.Recover(); err != nil {
		t.Fatalf("Recover: %v", err)
	}
	for i := 0; i < total; i++ {
		k := fmt.Sprintf("k-%d", i)
		v, ok := recStore.Get(k)
		if !ok || string(v.Data) != fmt.Sprintf("v-%d", i) {
			t.Fatalf("lost concurrent write %s during compaction: ok=%v val=%q", k, ok, v.Data)
		}
	}
}

func TestBoundedDecodeRejectsHugeCollectionCounts(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  []byte
	}{
		{name: "list", raw: []byte{0, wireTypeList, 1, 0, 0, 0, 'k', 0xff, 0xff, 0xff, 0x0f}},
		{name: "hash", raw: []byte{0, wireTypeHash, 1, 0, 0, 0, 'k', 0xff, 0xff, 0xff, 0x0f}},
		{name: "set", raw: []byte{0, wireTypeSet, 1, 0, 0, 0, 'k', 0xff, 0xff, 0xff, 0x0f}},
		{name: "zset", raw: []byte{0, wireTypeZSet, 1, 0, 0, 0, 'k', 0xff, 0xff, 0xff, 0x0f}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := decodeRecord(bytes.NewReader(tc.raw), DefaultMaxRecordBytes)
			if err == nil {
				t.Fatalf("expected bounded decode error for huge %s count", tc.name)
			}
		})
	}
}

// TestSubprocessCrashAndRestart spawns a real child OS process that writes AOF
// records under each fsync policy and terminates abruptly via os.Exit(99)
// without running defers or graceful shutdown.
func TestSubprocessCrashAndRestart(t *testing.T) {
	if os.Getenv("CACHEX_CRASH_HELPER") == "1" {
		dir := os.Getenv("CACHEX_CRASH_DIR")
		policy, err := ParseFsyncPolicy(os.Getenv("CACHEX_CRASH_POLICY"))
		if err != nil {
			os.Exit(2)
		}
		store := storage.NewMemoryStore()
		mgr := NewManager(store, Options{
			DataDir:    dir,
			AOFEnabled: true,
			AOFFsync:   policy,
		})
		if err := mgr.Start(context.Background()); err != nil {
			os.Exit(3)
		}
		store.Set("durable", storage.StringEntry([]byte("yes")))
		store.Set("gone", storage.StringEntry([]byte("temp")))
		store.Delete("gone")
		store.SetMany([]storage.KeyValue{
			{Key: "m1", Value: []byte("one")},
			{Key: "m2", Value: []byte("two")},
		})
		store.SetExpire("ttlkey", time.Now().Add(time.Hour))
		store.Set("ttlkey", storage.StringEntry([]byte("alive")))
		store.SetExpire("ttlkey", time.Now().Add(time.Hour))
		os.Exit(99) // abrupt termination simulating crash
	}

	for _, policy := range []FsyncPolicy{FsyncAlways, FsyncEverySec, FsyncNo} {
		t.Run(string(policy), func(t *testing.T) {
			dir := t.TempDir()
			cmd := exec.Command(os.Args[0], "-test.run=TestSubprocessCrashAndRestart")
			cmd.Env = append(os.Environ(),
				"CACHEX_CRASH_HELPER=1",
				"CACHEX_CRASH_DIR="+dir,
				"CACHEX_CRASH_POLICY="+string(policy),
			)
			err := cmd.Run()
			var exitErr *exec.ExitError
			if !errors.As(err, &exitErr) || exitErr.ExitCode() != 99 {
				t.Fatalf("expected child exit code 99, got err=%v", err)
			}

			recStore := storage.NewMemoryStore()
			recMgr := NewManager(recStore, Options{
				DataDir:    dir,
				AOFEnabled: true,
				AOFFsync:   policy,
			})
			if err := recMgr.Recover(); err != nil {
				t.Fatalf("Recover after crash: %v", err)
			}
			if v, ok := recStore.Get("durable"); !ok || string(v.Data) != "yes" {
				t.Fatalf("policy %s: durable key missing: ok=%v val=%q", policy, ok, v.Data)
			}
			if _, ok := recStore.Get("gone"); ok {
				t.Fatalf("policy %s: deleted key reappeared", policy)
			}
			m1, ok1 := recStore.Get("m1")
			m2, ok2 := recStore.Get("m2")
			if !ok1 || !ok2 || string(m1.Data) != "one" || string(m2.Data) != "two" {
				t.Fatalf("policy %s: atomic MSET lost: m1=%q(%v) m2=%q(%v)", policy, m1.Data, ok1, m2.Data, ok2)
			}
			if rem, hasExp, exists := recStore.TTL("ttlkey"); !exists || !hasExp || rem <= 0 {
				t.Fatalf("policy %s: TTL not preserved: rem=%s hasExp=%v exists=%v", policy, rem, hasExp, exists)
			}
		})
	}
}
