package persistence

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"cachex/internal/storage"
)

func TestSequenceUniquenessDuringOversizedCompactionAndConcurrentWrites(t *testing.T) {
	dir := t.TempDir()
	const maxRec = 256
	store := storage.NewMemoryStore()
	mgr := NewManager(store, Options{
		DataDir:         dir,
		AOFEnabled:      true,
		AOFFsync:        FsyncAlways,
		SnapshotEnabled: false,
		MaxRecordBytes:  maxRec,
	})
	if err := mgr.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}

	payload := strings.Repeat("p", 40)
	const total = 40
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < total; i++ {
			store.Set(fmt.Sprintf("k-%02d", i), storage.StringEntry([]byte(payload)))
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 6; i++ {
			if err := mgr.CompactAOF(); err != nil {
				t.Errorf("CompactAOF[%d]: %v", i, err)
			}
		}
	}()
	wg.Wait()
	if err := mgr.Stop(context.Background()); err != nil {
		t.Fatalf("Stop: %v", err)
	}

	// Verify every record in the resulting AOF has a strictly increasing unique Seq.
	aofPath := filepath.Join(dir, AOFFileName)
	replay, err := ReplayAOF(aofPath, maxRec, false)
	if err != nil {
		t.Fatalf("ReplayAOF: %v", err)
	}
	var prevSeq uint64
	for i, rec := range replay.Records {
		if i > 0 && rec.Seq <= prevSeq {
			t.Fatalf("non-monotonic or duplicate AOF seq at index %d: prev=%d cur=%d", i, prevSeq, rec.Seq)
		}
		prevSeq = rec.Seq
	}

	// Verify full dataset recovery with zero lost concurrent writes.
	recStore := storage.NewMemoryStore()
	recMgr := NewManager(recStore, Options{
		DataDir:         dir,
		AOFEnabled:      true,
		AOFFsync:        FsyncAlways,
		SnapshotEnabled: false,
		MaxRecordBytes:  maxRec,
	})
	if err := recMgr.Recover(); err != nil {
		t.Fatalf("Recover: %v", err)
	}
	for i := 0; i < total; i++ {
		k := fmt.Sprintf("k-%02d", i)
		v, ok := recStore.Get(k)
		if !ok || string(v.Data) != payload {
			t.Fatalf("lost key %s after concurrent oversized compaction: ok=%v", k, ok)
		}
	}
}

func TestCompactionFailureLatchesLastError(t *testing.T) {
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
	defer func() { _ = mgr.Stop(context.Background()) }()

	store.Set("k", storage.StringEntry([]byte("v")))
	injected := errors.New("compaction rename failed")
	mgr.mu.Lock()
	mgr.aof.renameFn = func(string, string) error { return injected }
	mgr.mu.Unlock()

	if err := mgr.CompactAOF(); !errors.Is(err, injected) {
		t.Fatalf("expected injected compaction error, got %v", err)
	}
	if !errors.Is(mgr.LastError(), injected) {
		t.Fatalf("expected latched LastError wrapping %v, got %v", injected, mgr.LastError())
	}
}
