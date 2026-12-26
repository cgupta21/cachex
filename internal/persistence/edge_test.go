package persistence

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"cachex/internal/storage"
)

func TestPersistenceEdgeCases(t *testing.T) {
	if _, err := ParseFsyncPolicy("invalid"); err == nil {
		t.Fatal("expected invalid fsync policy error")
	}

	dir := t.TempDir()
	store := storage.NewMemoryStore()
	mgr := NewManager(store, Options{
		DataDir:         dir,
		AOFEnabled:      true,
		AOFFsync:        FsyncEverySec,
		SnapshotEnabled: true,
	})
	if mgr.Name() != "persistence" {
		t.Fatalf("unexpected manager name: %q", mgr.Name())
	}
	if mgr.LastError() != nil {
		t.Fatalf("expected nil initial LastError, got %v", mgr.LastError())
	}
	if err := mgr.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	// Starting again is a no-op.
	if err := mgr.Start(context.Background()); err != nil {
		t.Fatalf("second Start: %v", err)
	}

	// Explicit Sync on dirty AOF.
	store.Set("syncme", storage.StringEntry([]byte("val")))
	mgr.mu.Lock()
	if err := mgr.aof.Sync(); err != nil {
		mgr.mu.Unlock()
		t.Fatalf("Sync: %v", err)
	}
	// Second Sync when clean is a no-op.
	if err := mgr.aof.Sync(); err != nil {
		mgr.mu.Unlock()
		t.Fatalf("clean Sync: %v", err)
	}
	mgr.mu.Unlock()

	if err := mgr.Stop(context.Background()); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	// Second Stop is a no-op.
	if err := mgr.Stop(context.Background()); err != nil {
		t.Fatalf("second Stop: %v", err)
	}

	// Disabled manager operations return clean errors.
	disabled := NewManager(storage.NewMemoryStore(), Options{})
	if err := disabled.Save(); err == nil {
		t.Fatal("expected Save error when data_dir empty")
	}
	if err := disabled.BGSave(); err == nil {
		t.Fatal("expected BGSave error when data_dir empty")
	}
	if err := disabled.CompactAOF(); err == nil {
		t.Fatal("expected CompactAOF error when AOF disabled")
	}

	// Snapshot version mismatch & bad magic.
	snapPath := filepath.Join(dir, "badver.snap")
	var buf bytes.Buffer
	buf.Write(snapshotMagic[:])
	writeUint32(&buf, 999)
	buf.Write(make([]byte, 12))
	checksum := checksumBytes(buf.Bytes())
	writeUint32(&buf, checksum)
	_ = os.WriteFile(snapPath, buf.Bytes(), 0o600)
	if _, err := LoadSnapshot(snapPath, DefaultMaxRecordBytes); !errors.Is(err, ErrUnsupportedVersion) {
		t.Fatalf("expected ErrUnsupportedVersion, got %v", err)
	}

	// Short snapshot rejected.
	shortPath := filepath.Join(dir, "short.snap")
	_ = os.WriteFile(shortPath, []byte("short"), 0o600)
	if _, err := LoadSnapshot(shortPath, DefaultMaxRecordBytes); !errors.Is(err, ErrCorruptSnapshot) {
		t.Fatalf("expected ErrCorruptSnapshot on short file, got %v", err)
	}

	// AOF invalid header, unsupported version, and unknown op.
	badAOF := filepath.Join(dir, "bad.aof")
	_ = os.WriteFile(badAOF, []byte("BADHDR\x00\x00\x01\x00\x00\x00"), 0o600)
	if _, err := ReplayAOF(badAOF, DefaultMaxRecordBytes, true); !errors.Is(err, ErrCorruptAOF) {
		t.Fatalf("expected ErrCorruptAOF on bad magic, got %v", err)
	}

	badVerAOF := filepath.Join(dir, "badver.aof")
	var abuf bytes.Buffer
	abuf.Write(aofMagic[:])
	writeUint32(&abuf, 999)
	_ = os.WriteFile(badVerAOF, abuf.Bytes(), 0o600)
	if _, err := ReplayAOF(badVerAOF, DefaultMaxRecordBytes, true); !errors.Is(err, ErrUnsupportedVersion) {
		t.Fatalf("expected ErrUnsupportedVersion on AOF, got %v", err)
	}

	// Decode unknown opcode and expiry flag.
	if _, err := decodeAOFPoad([]byte{0, 0, 0, 0, 0, 0, 0, 1, 99}, DefaultMaxRecordBytes); err == nil {
		t.Fatal("expected error for unknown AOF opcode")
	}
	if _, err := decodeRecord(bytes.NewReader([]byte{9}), DefaultMaxRecordBytes); err == nil {
		t.Fatal("expected error for invalid expiry flag")
	}
	if _, err := decodeRecord(bytes.NewReader([]byte{0, 99, 1, 0, 0, 0, 'k'}), DefaultMaxRecordBytes); err == nil {
		t.Fatal("expected error for invalid value type")
	}
}

func checksumBytes(b []byte) uint32 {
	var buf bytes.Buffer
	buf.Write(b)
	return crc32Checksum(buf.Bytes())
}

func crc32Checksum(b []byte) uint32 {
	var crc uint32 = 0xffffffff
	for _, v := range b {
		crc ^= uint32(v)
		for i := 0; i < 8; i++ {
			if crc&1 != 0 {
				crc = (crc >> 1) ^ 0x82f63b78
			} else {
				crc >>= 1
			}
		}
	}
	return ^crc
}
