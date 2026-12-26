package replication

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

const (
	frameFullSyncStart byte = 1
	frameFullSyncChunk byte = 2
	frameFullSyncEnd   byte = 3
	framePartialSync   byte = 4
	frameMutation      byte = 5
	framePing          byte = 6
	frameAck           byte = 7
	frameError         byte = 8

	maxChunkSize = 64 << 10 // 64 KiB
)

var (
	// ErrFrameTooLarge is returned when a replication frame exceeds the allowed bound.
	ErrFrameTooLarge = errors.New("replication frame exceeds max size")
)

func writeFrame(w io.Writer, frameType byte, payload []byte) error {
	var hdr [5]byte
	hdr[0] = frameType
	binary.LittleEndian.PutUint32(hdr[1:5], uint32(len(payload)))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	if len(payload) > 0 {
		if _, err := w.Write(payload); err != nil {
			return err
		}
	}
	return nil
}

func readFrame(r io.Reader, maxPayload int) (byte, []byte, error) {
	var hdr [5]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, err
	}
	t := hdr[0]
	n := binary.LittleEndian.Uint32(hdr[1:5])
	if maxPayload > 0 && int(n) > maxPayload {
		return 0, nil, fmt.Errorf("%w: %d > %d", ErrFrameTooLarge, n, maxPayload)
	}
	if n == 0 {
		return t, nil, nil
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return 0, nil, err
	}
	return t, buf, nil
}
