package persistence

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"

	"cachex/internal/storage"
)

func TestOversizedStandaloneCompactionSplitsIntoBoundedChunks(t *testing.T) {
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

	const count = 20
	payload := strings.Repeat("x", 40)
	for i := 0; i < count; i++ {
		store.Set(fmt.Sprintf("key-%02d", i), storage.StringEntry([]byte(payload)))
	}
	// Delete a few keys to confirm tombstones do not survive compaction.
	store.Delete("key-01", "key-05", "key-19")

	// Total dataset size (>800 bytes) far exceeds maxRec (256 bytes).
	if err := mgr.CompactAOF(); err != nil {
		t.Fatalf("CompactAOF failed on dataset > MaxRecordBytes: %v", err)
	}
	// Write one more key after compaction to verify seq ordering stays strictly monotonic.
	store.Set("after-compact", storage.StringEntry([]byte("ok")))

	if err := mgr.Stop(context.Background()); err != nil {
		t.Fatalf("Stop: %v", err)
	}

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

	for i := 0; i < count; i++ {
		k := fmt.Sprintf("key-%02d", i)
		v, ok := recStore.Get(k)
		if i == 1 || i == 5 || i == 19 {
			if ok {
				t.Fatalf("deleted key %s reappeared after chunked compaction", k)
			}
			continue
		}
		if !ok || string(v.Data) != payload {
			t.Fatalf("key %s mismatch after chunked compaction: ok=%v len=%d", k, ok, len(v.Data))
		}
	}
	if v, ok := recStore.Get("after-compact"); !ok || string(v.Data) != "ok" {
		t.Fatalf("post-compaction key missing: ok=%v val=%q", ok, v.Data)
	}
}

func FuzzReplayAOFBytes(f *testing.F) {
	var valid bytes.Buffer
	_ = writeAOFHeader(&valid)
	frame, _ := encodeAOFRecord(storage.Mutation{
		Seq:   1,
		Op:    storage.MutationSet,
		Key:   "k",
		Entry: storage.StringEntry([]byte("v")),
	}, DefaultMaxRecordBytes)
	valid.Write(frame)
	f.Add(valid.Bytes())
	f.Add([]byte("CXAOF\x00\x00\x00\x01\x00\x00\x00"))

	f.Fuzz(func(t *testing.T, data []byte) {
		_, _ = ReplayAOFBytes(data, 4096)
	})
}

func FuzzLoadSnapshotBytes(f *testing.F) {
	store := storage.NewMemoryStore()
	store.Set("k", storage.StringEntry([]byte("v")))
	f.Add([]byte("CXSNAP\x00\x00\x01\x00\x00\x00"))

	f.Fuzz(func(t *testing.T, data []byte) {
		_, _ = LoadSnapshotBytes(data, 4096)
	})
}

func FuzzDecodeRecord(f *testing.F) {
	var buf bytes.Buffer
	_ = encodeRecord(&buf, storage.SnapshotRecord{
		Key:   "k",
		Entry: storage.StringEntry([]byte("v")),
	}, DefaultMaxRecordBytes)
	f.Add(buf.Bytes())
	f.Add([]byte{0, 1, 0, 0, 0, 0})

	f.Fuzz(func(t *testing.T, data []byte) {
		_, _ = decodeRecord(bytes.NewReader(data), 4096)
	})
}
