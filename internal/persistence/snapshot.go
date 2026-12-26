package persistence

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"os"
	"path/filepath"
	"time"

	"cachex/internal/storage"
)

var snapshotMagic = [8]byte{'C', 'X', 'S', 'N', 'A', 'P', 0, 0}

// SaveSnapshot writes snap to path atomically using a synced temporary file
// and os.Rename, protected by a CRC32C checksum.
func SaveSnapshot(path string, snap storage.SnapshotData, maxRecordBytes int) error {
	data, err := EncodeSnapshotBytes(snap, maxRecordBytes)
	if err != nil {
		return err
	}
	return writeFileAtomic(path, data)
}

// EncodeSnapshotBytes serializes snap into the versioned, CRC32C-checksummed
// CXSNAP binary format in memory (reused by replication full sync).
func EncodeSnapshotBytes(snap storage.SnapshotData, maxRecordBytes int) ([]byte, error) {
	if maxRecordBytes <= 0 {
		maxRecordBytes = DefaultMaxRecordBytes
	}

	var buf bytes.Buffer
	buf.Write(snapshotMagic[:])
	writeUint32(&buf, FormatVersion)
	var seqBuf [8]byte
	binary.LittleEndian.PutUint64(seqBuf[:], snap.Sequence)
	buf.Write(seqBuf[:])
	writeUint32(&buf, uint32(len(snap.Records)))

	var recBuf bytes.Buffer
	for _, rec := range snap.Records {
		recBuf.Reset()
		if err := encodeRecord(&recBuf, rec, maxRecordBytes); err != nil {
			return nil, fmt.Errorf("encode snapshot key %q: %w", rec.Key, err)
		}
		buf.Write(recBuf.Bytes())
	}

	checksum := crc32.Checksum(buf.Bytes(), crc32cTable)
	writeUint32(&buf, checksum)
	return buf.Bytes(), nil
}

// LoadSnapshot reads, validates, and decodes a binary snapshot file from path.
func LoadSnapshot(path string, maxRecordBytes int) (storage.SnapshotData, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return storage.SnapshotData{}, err
	}
	return LoadSnapshotBytes(data, maxRecordBytes)
}

// LoadSnapshotBytes validates and decodes a binary snapshot entirely in memory.
func LoadSnapshotBytes(data []byte, maxRecordBytes int) (storage.SnapshotData, error) {
	if maxRecordBytes <= 0 {
		maxRecordBytes = DefaultMaxRecordBytes
	}

	// Minimum size: 8 magic + 4 version + 8 seq + 4 count + 4 crc = 28 bytes.
	if len(data) < 28 {
		return storage.SnapshotData{}, fmt.Errorf("%w: file too short (%d bytes)", ErrCorruptSnapshot, len(data))
	}

	body := data[:len(data)-4]
	wantCRC := binary.LittleEndian.Uint32(data[len(data)-4:])
	gotCRC := crc32.Checksum(body, crc32cTable)
	if gotCRC != wantCRC {
		return storage.SnapshotData{}, fmt.Errorf("%w: checksum mismatch (got 0x%08x, want 0x%08x)", ErrCorruptSnapshot, gotCRC, wantCRC)
	}

	r := bytes.NewReader(body)
	var magic [8]byte
	_, _ = r.Read(magic[:])
	if magic != snapshotMagic {
		return storage.SnapshotData{}, fmt.Errorf("%w: invalid magic header", ErrCorruptSnapshot)
	}

	version, err := readUint32(r)
	if err != nil {
		return storage.SnapshotData{}, fmt.Errorf("%w: %v", ErrCorruptSnapshot, err)
	}
	if version != FormatVersion {
		return storage.SnapshotData{}, fmt.Errorf("%w: got %d, want %d", ErrUnsupportedVersion, version, FormatVersion)
	}

	var seqBuf [8]byte
	if _, err := r.Read(seqBuf[:]); err != nil {
		return storage.SnapshotData{}, fmt.Errorf("%w: %v", ErrCorruptSnapshot, err)
	}
	seq := binary.LittleEndian.Uint64(seqBuf[:])

	count, err := readUint32(r)
	if err != nil {
		return storage.SnapshotData{}, fmt.Errorf("%w: %v", ErrCorruptSnapshot, err)
	}
	if int(count) > r.Len() {
		return storage.SnapshotData{}, fmt.Errorf("%w: invalid record count %d", ErrCorruptSnapshot, count)
	}

	records := make([]storage.SnapshotRecord, 0, int(count))
	for i := uint32(0); i < count; i++ {
		rec, err := decodeRecord(r, maxRecordBytes)
		if err != nil {
			return storage.SnapshotData{}, fmt.Errorf("%w: record %d: %v", ErrCorruptSnapshot, i, err)
		}
		records = append(records, rec)
	}
	if r.Len() != 0 {
		return storage.SnapshotData{}, fmt.Errorf("%w: %d trailing bytes in snapshot body", ErrCorruptSnapshot, r.Len())
	}

	return storage.SnapshotData{
		Sequence: seq,
		Records:  records,
	}, nil
}

func writeFileAtomic(path string, data []byte) error {
	return writeFileAtomicWith(path, data, func(f *os.File) error { return f.Sync() }, os.Rename)
}

func writeFileAtomicWith(path string, data []byte, syncFn func(*os.File) error, renameFn func(oldpath, newpath string) error) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}

	tmpPath := fmt.Sprintf("%s.tmp.%d.%d", path, os.Getpid(), time.Now().UnixNano())
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = f.Close()
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := f.Write(data); err != nil {
		return err
	}
	if err := syncFn(f); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := renameFn(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}
