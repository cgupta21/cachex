package persistence

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"math"

	"cachex/internal/storage"
)

const (
	// FormatVersion is the current binary persistence schema version.
	FormatVersion uint32 = 1
	// DefaultMaxRecordBytes bounds the size of any single AOF/snapshot record.
	DefaultMaxRecordBytes int = 4 << 20
)

const (
	wireTypeString byte = 1
	wireTypeList   byte = 2
	wireTypeHash   byte = 3
	wireTypeSet    byte = 4
	wireTypeZSet   byte = 5
)

var (
	crc32cTable = crc32.MakeTable(crc32.Castagnoli)

	// ErrUnsupportedVersion is returned when loading a file with an unknown version.
	ErrUnsupportedVersion = errors.New("unsupported persistence format version")
	// ErrCorruptSnapshot is returned when a snapshot fails magic, framing, or CRC validation.
	ErrCorruptSnapshot = errors.New("corrupt snapshot")
	// ErrCorruptAOF is returned when an AOF fails magic, framing, or mid-file CRC validation.
	ErrCorruptAOF = errors.New("corrupt AOF")
	// ErrRecordTooLarge is returned when a record exceeds MaxRecordBytes.
	ErrRecordTooLarge = errors.New("persistence record exceeds max size")
	// ErrSaveInProgress is returned when BGSAVE is requested while one is running.
	ErrSaveInProgress = errors.New("background save already in progress")
)

func encodeRecord(buf *bytes.Buffer, rec storage.SnapshotRecord, maxBytes int) error {
	if rec.HasExpiry {
		buf.WriteByte(1)
		var b [8]byte
		binary.LittleEndian.PutUint64(b[:], uint64(rec.ExpiresAt))
		buf.Write(b[:])
	} else {
		buf.WriteByte(0)
	}

	switch rec.Entry.Type {
	case storage.TypeString:
		buf.WriteByte(wireTypeString)
		writeBytes(buf, []byte(rec.Key))
		writeBytes(buf, rec.Entry.Data)

	case storage.TypeList:
		buf.WriteByte(wireTypeList)
		writeBytes(buf, []byte(rec.Key))
		items := rec.Entry.List.Range(0, -1)
		writeUint32(buf, uint32(len(items)))
		for _, item := range items {
			writeBytes(buf, item)
		}

	case storage.TypeHash:
		buf.WriteByte(wireTypeHash)
		writeBytes(buf, []byte(rec.Key))
		pairs := rec.Entry.Hash.GetAll()
		writeUint32(buf, uint32(len(pairs)))
		for _, p := range pairs {
			writeBytes(buf, []byte(p.Key))
			writeBytes(buf, p.Value)
		}

	case storage.TypeSet:
		buf.WriteByte(wireTypeSet)
		writeBytes(buf, []byte(rec.Key))
		members := rec.Entry.Set.Members()
		writeUint32(buf, uint32(len(members)))
		for _, m := range members {
			writeBytes(buf, []byte(m))
		}

	case storage.TypeZSet:
		buf.WriteByte(wireTypeZSet)
		writeBytes(buf, []byte(rec.Key))
		entries := rec.Entry.ZSet.Range(0, -1)
		writeUint32(buf, uint32(len(entries)))
		for _, e := range entries {
			var b [8]byte
			binary.LittleEndian.PutUint64(b[:], math.Float64bits(e.Score))
			buf.Write(b[:])
			writeBytes(buf, []byte(e.Member))
		}

	default:
		return fmt.Errorf("unsupported value type %q", rec.Entry.Type)
	}

	if maxBytes > 0 && buf.Len() > maxBytes {
		return ErrRecordTooLarge
	}
	return nil
}

func decodeRecord(r *bytes.Reader, maxBytes int) (storage.SnapshotRecord, error) {
	var rec storage.SnapshotRecord

	expFlag, err := r.ReadByte()
	if err != nil {
		return rec, err
	}
	switch expFlag {
	case 0:
	case 1:
		var b [8]byte
		if _, err := io.ReadFull(r, b[:]); err != nil {
			return rec, err
		}
		rec.HasExpiry = true
		rec.ExpiresAt = int64(binary.LittleEndian.Uint64(b[:]))
	default:
		return rec, fmt.Errorf("invalid expiry flag 0x%02x", expFlag)
	}

	valType, err := r.ReadByte()
	if err != nil {
		return rec, err
	}
	keyBytes, err := readBytes(r, maxBytes)
	if err != nil {
		return rec, err
	}
	rec.Key = string(keyBytes)

	switch valType {
	case wireTypeString:
		data, err := readBytes(r, maxBytes)
		if err != nil {
			return rec, err
		}
		rec.Entry = storage.StringEntry(data)

	case wireTypeList:
		count, err := readUint32(r)
		if err != nil {
			return rec, err
		}
		if int64(count)*4 > int64(r.Len()) {
			return rec, ErrCorruptSnapshot
		}
		l := storage.NewList()
		for i := uint32(0); i < count; i++ {
			item, err := readBytes(r, maxBytes)
			if err != nil {
				return rec, err
			}
			l.PushBack(item)
		}
		rec.Entry = storage.ListEntry(l)

	case wireTypeHash:
		count, err := readUint32(r)
		if err != nil {
			return rec, err
		}
		if int64(count)*8 > int64(r.Len()) {
			return rec, ErrCorruptSnapshot
		}
		h := storage.NewHash()
		for i := uint32(0); i < count; i++ {
			field, err := readBytes(r, maxBytes)
			if err != nil {
				return rec, err
			}
			val, err := readBytes(r, maxBytes)
			if err != nil {
				return rec, err
			}
			h.Set(string(field), val)
		}
		rec.Entry = storage.HashEntry(h)

	case wireTypeSet:
		count, err := readUint32(r)
		if err != nil {
			return rec, err
		}
		if int64(count)*4 > int64(r.Len()) {
			return rec, ErrCorruptSnapshot
		}
		s := storage.NewSet()
		for i := uint32(0); i < count; i++ {
			member, err := readBytes(r, maxBytes)
			if err != nil {
				return rec, err
			}
			s.Add(string(member))
		}
		rec.Entry = storage.SetEntry(s)

	case wireTypeZSet:
		count, err := readUint32(r)
		if err != nil {
			return rec, err
		}
		if int64(count)*12 > int64(r.Len()) {
			return rec, ErrCorruptSnapshot
		}
		z := storage.NewZSet()
		for i := uint32(0); i < count; i++ {
			var b [8]byte
			if _, err := io.ReadFull(r, b[:]); err != nil {
				return rec, err
			}
			score := math.Float64frombits(binary.LittleEndian.Uint64(b[:]))
			member, err := readBytes(r, maxBytes)
			if err != nil {
				return rec, err
			}
			if _, err := z.Add(string(member), score); err != nil {
				return rec, err
			}
		}
		rec.Entry = storage.ZSetEntryVal(z)

	default:
		return rec, fmt.Errorf("invalid value type byte 0x%02x", valType)
	}

	return rec, nil
}

func writeUint32(buf *bytes.Buffer, v uint32) {
	var b [4]byte
	binary.LittleEndian.PutUint32(b[:], v)
	buf.Write(b[:])
}

func writeBytes(buf *bytes.Buffer, b []byte) {
	writeUint32(buf, uint32(len(b)))
	if len(b) > 0 {
		buf.Write(b)
	}
}

func readUint32(r *bytes.Reader) (uint32, error) {
	var b [4]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint32(b[:]), nil
}

func readBytes(r *bytes.Reader, maxBytes int) ([]byte, error) {
	n, err := readUint32(r)
	if err != nil {
		return nil, err
	}
	if maxBytes > 0 && int64(n) > int64(maxBytes) {
		return nil, ErrRecordTooLarge
	}
	if int64(n) > int64(r.Len()) {
		return nil, io.ErrUnexpectedEOF
	}
	out := make([]byte, int(n))
	if n > 0 {
		if _, err := io.ReadFull(r, out); err != nil {
			return nil, err
		}
	}
	return out, nil
}
