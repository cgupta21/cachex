package persistence

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"cachex/internal/storage"
)

var aofMagic = [8]byte{'C', 'X', 'A', 'O', 'F', 0, 0, 0}

// FsyncPolicy controls how aggressively AOF writes are flushed to durable
// storage.
type FsyncPolicy string

const (
	// FsyncAlways calls fsync synchronously after every appended record.
	FsyncAlways FsyncPolicy = "always"
	// FsyncEverySec calls fsync once per second in the background when dirty.
	FsyncEverySec FsyncPolicy = "everysec"
	// FsyncNo delegates flushing entirely to the operating system page cache.
	FsyncNo FsyncPolicy = "no"
)

// ParseFsyncPolicy validates and normalizes an fsync policy string.
func ParseFsyncPolicy(raw string) (FsyncPolicy, error) {
	switch FsyncPolicy(strings.ToLower(strings.TrimSpace(raw))) {
	case FsyncAlways:
		return FsyncAlways, nil
	case FsyncEverySec:
		return FsyncEverySec, nil
	case FsyncNo:
		return FsyncNo, nil
	default:
		return "", fmt.Errorf("unsupported AOF fsync policy %q", raw)
	}
}

// AOFWriter appends framed, checksummed binary mutation records to an AOF file.
type AOFWriter struct {
	mu             sync.Mutex
	path           string
	file           *os.File
	fsyncPolicy    FsyncPolicy
	maxRecordBytes int
	dirty          bool
	stopCh         chan struct{}
	wg             sync.WaitGroup
	closed         bool
	syncFn         func(*os.File) error
	renameFn       func(oldpath, newpath string) error
}

// OpenAOFWriter opens or creates an AOF file at path, writing the CXAOF header
// when the file is empty.
func OpenAOFWriter(path string, policy FsyncPolicy, maxRecordBytes int) (*AOFWriter, error) {
	if maxRecordBytes <= 0 {
		maxRecordBytes = DefaultMaxRecordBytes
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}

	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}

	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if info.Size() == 0 {
		if err := writeAOFHeader(f); err != nil {
			_ = f.Close()
			return nil, err
		}
		if policy != FsyncNo {
			if err := f.Sync(); err != nil {
				_ = f.Close()
				return nil, err
			}
		}
	}

	w := &AOFWriter{
		path:           path,
		file:           f,
		fsyncPolicy:    policy,
		maxRecordBytes: maxRecordBytes,
		syncFn:         func(f *os.File) error { return f.Sync() },
		renameFn:       os.Rename,
	}

	if policy == FsyncEverySec {
		w.stopCh = make(chan struct{})
		w.wg.Add(1)
		go w.fsyncLoop()
	}

	return w, nil
}

func writeAOFHeader(w io.Writer) error {
	var hdr [12]byte
	copy(hdr[0:8], aofMagic[:])
	binary.LittleEndian.PutUint32(hdr[8:12], FormatVersion)
	_, err := w.Write(hdr[:])
	return err
}

// Append writes a single checksummed mutation record to the AOF.
func (w *AOFWriter) Append(m storage.Mutation) error {
	frame, err := encodeAOFRecord(m, w.maxRecordBytes)
	if err != nil {
		return err
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return os.ErrClosed
	}

	if _, err := w.file.Write(frame); err != nil {
		return err
	}
	w.dirty = true

	if w.fsyncPolicy == FsyncAlways {
		if err := w.syncFn(w.file); err != nil {
			return err
		}
		w.dirty = false
	}
	return nil
}

// Sync explicitly fsyncs the AOF file when dirty.
func (w *AOFWriter) Sync() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed || w.file == nil {
		return nil
	}
	if !w.dirty {
		return nil
	}
	if err := w.syncFn(w.file); err != nil {
		return err
	}
	w.dirty = false
	return nil
}

// Compact atomically rewrites the AOF from snap using bounded-size records
// (splitting into multiple MutationBatch chunks when the dataset exceeds
// maxRecordBytes). It returns the highest sequence number written so callers
// can advance the store sequence counter when SnapshotEnabled is false.
func (w *AOFWriter) Compact(snap storage.SnapshotData) error {
	_, err := w.CompactWithSeq(snap)
	return err
}

// CompactWithSeq performs bounded atomic compaction and returns the last
// sequence number written into the compacted AOF.
func (w *AOFWriter) CompactWithSeq(snap storage.SnapshotData) (uint64, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return 0, os.ErrClosed
	}

	tmpPath := fmt.Sprintf("%s.compact.%d.%d", w.path, os.Getpid(), time.Now().UnixNano())
	tf, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return 0, err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = tf.Close()
			_ = os.Remove(tmpPath)
		}
	}()

	if err := writeAOFHeader(tf); err != nil {
		return 0, err
	}

	lastSeq := snap.Sequence
	if len(snap.Records) > 0 {
		// Emit Flush first at a strictly advancing sequence so older state is
		// cleanly replaced even when SnapshotEnabled is false.
		lastSeq++
		flushFrame, err := encodeAOFRecord(storage.Mutation{
			Seq: lastSeq,
			Op:  storage.MutationFlush,
		}, w.maxRecordBytes)
		if err != nil {
			return 0, err
		}
		if _, err := tf.Write(flushFrame); err != nil {
			return 0, err
		}

		// Pack live records into chunks strictly bounded by maxRecordBytes.
		var chunk []storage.Mutation
		for _, rec := range snap.Records {
			item := storage.Mutation{
				Op:        storage.MutationSet,
				Key:       rec.Key,
				Entry:     rec.Entry,
				HasExpiry: rec.HasExpiry,
				ExpiresAt: rec.ExpiresAt,
			}
			candidate := append(chunk, item)
			testSeq := lastSeq + 1
			frame, err := encodeAOFRecord(storage.Mutation{
				Seq:   testSeq,
				Op:    storage.MutationBatch,
				Batch: candidate,
			}, w.maxRecordBytes)
			if errors.Is(err, ErrRecordTooLarge) && len(chunk) > 0 {
				// Flush current chunk first, then start a new chunk with item.
				lastSeq++
				flushChunk, ferr := encodeAOFRecord(storage.Mutation{
					Seq:   lastSeq,
					Op:    storage.MutationBatch,
					Batch: chunk,
				}, w.maxRecordBytes)
				if ferr != nil {
					return 0, ferr
				}
				if _, werr := tf.Write(flushChunk); werr != nil {
					return 0, werr
				}
				chunk = []storage.Mutation{item}
				// Verify single item fits within maxRecordBytes.
				if _, serr := encodeAOFRecord(storage.Mutation{
					Seq:   lastSeq + 1,
					Op:    storage.MutationBatch,
					Batch: chunk,
				}, w.maxRecordBytes); serr != nil {
					return 0, serr
				}
				continue
			}
			if err != nil {
				return 0, err
			}
			chunk = candidate
			_ = frame
		}

		if len(chunk) > 0 {
			lastSeq++
			frame, err := encodeAOFRecord(storage.Mutation{
				Seq:   lastSeq,
				Op:    storage.MutationBatch,
				Batch: chunk,
			}, w.maxRecordBytes)
			if err != nil {
				return 0, err
			}
			if _, err := tf.Write(frame); err != nil {
				return 0, err
			}
		}
	}

	if err := w.syncFn(tf); err != nil {
		return 0, err
	}
	if err := tf.Close(); err != nil {
		return 0, err
	}

	// Close current file handle before rename (required on Windows).
	if w.file != nil {
		_ = w.file.Close()
		w.file = nil
	}
	if err := w.renameFn(tmpPath, w.path); err != nil {
		// Attempt to reopen original file on failure so writer stays usable.
		w.file, _ = os.OpenFile(w.path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600)
		return 0, err
	}
	cleanup = false

	nf, err := os.OpenFile(w.path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600)
	if err != nil {
		return 0, err
	}
	w.file = nf
	w.dirty = false
	return lastSeq, nil
}

// Close stops background fsync, performs a final sync (unless policy is no),
// and closes the underlying file.
func (w *AOFWriter) Close() error {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return nil
	}
	w.closed = true
	stopCh := w.stopCh
	w.mu.Unlock()

	if stopCh != nil {
		close(stopCh)
		w.wg.Wait()
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file == nil {
		return nil
	}
	var syncErr error
	if w.fsyncPolicy != FsyncNo && w.dirty {
		syncErr = w.file.Sync()
		w.dirty = false
	}
	closeErr := w.file.Close()
	w.file = nil
	return errors.Join(syncErr, closeErr)
}

func (w *AOFWriter) fsyncLoop() {
	defer w.wg.Done()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-w.stopCh:
			return
		case <-ticker.C:
			_ = w.Sync()
		}
	}
}

// EncodeAOFRecord encodes a single Mutation into a CRC32C-framed binary record
// (reused by primary-replica replication).
func EncodeAOFRecord(m storage.Mutation, maxBytes int) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxRecordBytes
	}
	return encodeAOFRecord(m, maxBytes)
}

// DecodeAOFRecord validates and decodes a single CRC32C-framed binary record
// produced by EncodeAOFRecord.
func DecodeAOFRecord(frame []byte, maxBytes int) (storage.Mutation, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxRecordBytes
	}
	if len(frame) < 8 {
		return storage.Mutation{}, fmt.Errorf("%w: frame too short (%d bytes)", ErrCorruptAOF, len(frame))
	}
	payloadLen := int(binary.LittleEndian.Uint32(frame[0:4]))
	if payloadLen < 0 || payloadLen > maxBytes || 4+payloadLen+4 != len(frame) {
		return storage.Mutation{}, fmt.Errorf("%w: invalid frame length %d", ErrCorruptAOF, payloadLen)
	}
	payload := frame[4 : 4+payloadLen]
	wantCRC := binary.LittleEndian.Uint32(frame[4+payloadLen:])
	gotCRC := crc32.Checksum(payload, crc32cTable)
	if gotCRC != wantCRC {
		return storage.Mutation{}, fmt.Errorf("%w: checksum mismatch", ErrCorruptAOF)
	}
	return decodeAOFPoad(payload, maxBytes)
}

func encodeAOFRecord(m storage.Mutation, maxBytes int) ([]byte, error) {
	var payload bytes.Buffer
	var seqBuf [8]byte
	binary.LittleEndian.PutUint64(seqBuf[:], m.Seq)
	payload.Write(seqBuf[:])
	payload.WriteByte(byte(m.Op))

	switch m.Op {
	case storage.MutationSet:
		rec := storage.SnapshotRecord{
			Key:       m.Key,
			Entry:     m.Entry,
			HasExpiry: m.HasExpiry,
			ExpiresAt: m.ExpiresAt,
		}
		if err := encodeRecord(&payload, rec, maxBytes); err != nil {
			return nil, err
		}

	case storage.MutationDelete:
		writeBytes(&payload, []byte(m.Key))

	case storage.MutationFlush:
		// No body.

	case storage.MutationBatch:
		writeUint32(&payload, uint32(len(m.Batch)))
		for _, sub := range m.Batch {
			payload.WriteByte(byte(sub.Op))
			switch sub.Op {
			case storage.MutationSet:
				rec := storage.SnapshotRecord{
					Key:       sub.Key,
					Entry:     sub.Entry,
					HasExpiry: sub.HasExpiry,
					ExpiresAt: sub.ExpiresAt,
				}
				if err := encodeRecord(&payload, rec, maxBytes); err != nil {
					return nil, err
				}
			case storage.MutationDelete:
				writeBytes(&payload, []byte(sub.Key))
			case storage.MutationFlush:
				// No body.
			default:
				return nil, fmt.Errorf("unsupported batch sub-op %d", sub.Op)
			}
			if maxBytes > 0 && payload.Len() > maxBytes {
				return nil, ErrRecordTooLarge
			}
		}

	default:
		return nil, fmt.Errorf("unsupported mutation op %d", m.Op)
	}

	if maxBytes > 0 && payload.Len() > maxBytes {
		return nil, ErrRecordTooLarge
	}

	crc := crc32.Checksum(payload.Bytes(), crc32cTable)
	var frame bytes.Buffer
	writeUint32(&frame, uint32(payload.Len()))
	frame.Write(payload.Bytes())
	writeUint32(&frame, crc)
	return frame.Bytes(), nil
}

// ReplayResult summarizes an AOF replay run.
type ReplayResult struct {
	Records   []storage.Mutation
	Truncated bool
	ValidSize int64
}

// ReplayAOFBytes decodes and validates AOF records entirely in memory.
// It is suitable for fast fuzzing and unit verification without disk I/O.
func ReplayAOFBytes(data []byte, maxRecordBytes int) (ReplayResult, error) {
	if maxRecordBytes <= 0 {
		maxRecordBytes = DefaultMaxRecordBytes
	}
	return replayAOFReader(bytes.NewReader(data), maxRecordBytes, true)
}

func replayAOFReader(r io.Reader, maxRecordBytes int, truncateTail bool) (ReplayResult, error) {
	var hdr [12]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return ReplayResult{}, fmt.Errorf("%w: invalid header: %v", ErrCorruptAOF, err)
	}
	var magic [8]byte
	copy(magic[:], hdr[0:8])
	if magic != aofMagic {
		return ReplayResult{}, fmt.Errorf("%w: invalid magic", ErrCorruptAOF)
	}
	version := binary.LittleEndian.Uint32(hdr[8:12])
	if version != FormatVersion {
		return ReplayResult{}, fmt.Errorf("%w: got %d, want %d", ErrUnsupportedVersion, version, FormatVersion)
	}

	offset := int64(12)
	var result ReplayResult
	result.ValidSize = offset

	for {
		var lenBuf [4]byte
		_, err := io.ReadFull(r, lenBuf[:])
		if errors.Is(err, io.EOF) {
			break
		}
		if errors.Is(err, io.ErrUnexpectedEOF) {
			if truncateTail {
				result.Truncated = true
				break
			}
			return ReplayResult{}, fmt.Errorf("%w: truncated length prefix at offset %d", ErrCorruptAOF, offset)
		}
		if err != nil {
			return ReplayResult{}, err
		}

		payloadLen := binary.LittleEndian.Uint32(lenBuf[:])
		if int64(payloadLen) > int64(maxRecordBytes) {
			return ReplayResult{}, fmt.Errorf("%w: length %d > max %d", ErrRecordTooLarge, payloadLen, maxRecordBytes)
		}

		body := make([]byte, int(payloadLen)+4)
		_, err = io.ReadFull(r, body)
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			if truncateTail {
				result.Truncated = true
				break
			}
			return ReplayResult{}, fmt.Errorf("%w: truncated record at offset %d", ErrCorruptAOF, offset)
		}
		if err != nil {
			return ReplayResult{}, err
		}

		payload := body[:payloadLen]
		wantCRC := binary.LittleEndian.Uint32(body[payloadLen:])
		gotCRC := crc32.Checksum(payload, crc32cTable)
		if gotCRC != wantCRC {
			return ReplayResult{}, fmt.Errorf("%w: checksum mismatch at offset %d", ErrCorruptAOF, offset)
		}

		m, err := decodeAOFPoad(payload, maxRecordBytes)
		if err != nil {
			return ReplayResult{}, fmt.Errorf("%w: record at offset %d: %v", ErrCorruptAOF, offset, err)
		}

		result.Records = append(result.Records, m)
		offset += 4 + int64(payloadLen) + 4
		result.ValidSize = offset
	}

	return result, nil
}

// ReplayAOF reads and validates all framed records from path.
// If truncateTail is true, a partial trailing record (from a sudden crash)
// stops replay cleanly and truncates the file back to the last valid offset.
// Mid-file CRC mismatches and invalid opcodes always return ErrCorruptAOF.
func ReplayAOF(path string, maxRecordBytes int, truncateTail bool) (ReplayResult, error) {
	if maxRecordBytes <= 0 {
		maxRecordBytes = DefaultMaxRecordBytes
	}

	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return ReplayResult{}, err
	}
	defer func() { _ = f.Close() }()

	result, err := replayAOFReader(f, maxRecordBytes, truncateTail)
	if err != nil {
		return ReplayResult{}, err
	}

	if result.Truncated && truncateTail {
		if err := f.Truncate(result.ValidSize); err != nil {
			return ReplayResult{}, err
		}
		_ = f.Sync()
	}

	return result, nil
}

func decodeAOFPoad(payload []byte, maxBytes int) (storage.Mutation, error) {
	if len(payload) < 9 {
		return storage.Mutation{}, errors.New("payload too short")
	}
	r := bytes.NewReader(payload)
	var seqBuf [8]byte
	_, _ = r.Read(seqBuf[:])
	seq := binary.LittleEndian.Uint64(seqBuf[:])

	opByte, _ := r.ReadByte()
	op := storage.MutationOp(opByte)

	switch op {
	case storage.MutationSet:
		rec, err := decodeRecord(r, maxBytes)
		if err != nil {
			return storage.Mutation{}, err
		}
		return storage.Mutation{
			Seq:       seq,
			Op:        op,
			Key:       rec.Key,
			Entry:     rec.Entry,
			HasExpiry: rec.HasExpiry,
			ExpiresAt: rec.ExpiresAt,
		}, nil

	case storage.MutationDelete:
		keyBytes, err := readBytes(r, maxBytes)
		if err != nil {
			return storage.Mutation{}, err
		}
		return storage.Mutation{
			Seq: seq,
			Op:  op,
			Key: string(keyBytes),
		}, nil

	case storage.MutationFlush:
		return storage.Mutation{
			Seq: seq,
			Op:  op,
		}, nil

	case storage.MutationBatch:
		count, err := readUint32(r)
		if err != nil {
			return storage.Mutation{}, err
		}
		if int64(count) > int64(r.Len()) {
			return storage.Mutation{}, errors.New("invalid batch count")
		}
		batch := make([]storage.Mutation, 0, int(count))
		for i := uint32(0); i < count; i++ {
			subOpByte, err := r.ReadByte()
			if err != nil {
				return storage.Mutation{}, err
			}
			subOp := storage.MutationOp(subOpByte)
			switch subOp {
			case storage.MutationSet:
				rec, err := decodeRecord(r, maxBytes)
				if err != nil {
					return storage.Mutation{}, err
				}
				batch = append(batch, storage.Mutation{
					Op:        subOp,
					Key:       rec.Key,
					Entry:     rec.Entry,
					HasExpiry: rec.HasExpiry,
					ExpiresAt: rec.ExpiresAt,
				})
			case storage.MutationDelete:
				keyBytes, err := readBytes(r, maxBytes)
				if err != nil {
					return storage.Mutation{}, err
				}
				batch = append(batch, storage.Mutation{
					Op:  subOp,
					Key: string(keyBytes),
				})
			case storage.MutationFlush:
				batch = append(batch, storage.Mutation{Op: subOp})
			default:
				return storage.Mutation{}, fmt.Errorf("unknown batch sub-op %d", subOp)
			}
		}
		return storage.Mutation{
			Seq:   seq,
			Op:    op,
			Batch: batch,
		}, nil

	default:
		return storage.Mutation{}, fmt.Errorf("unknown mutation op %d", op)
	}
}
