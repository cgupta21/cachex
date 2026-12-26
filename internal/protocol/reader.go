package protocol

import (
	"bufio"
	"fmt"
	"io"
	"strconv"
)

// Reader decodes RESP2 values and commands from an io.Reader while enforcing
// configured resource limits before allocation.
type Reader struct {
	br     *bufio.Reader
	limits Limits
}

// NewReader creates a RESP2 Reader wrapping r with the given limits. Zero or
// negative limit fields fall back to DefaultLimits.
func NewReader(r io.Reader, limits Limits) *Reader {
	br, ok := r.(*bufio.Reader)
	if !ok {
		br = bufio.NewReader(r)
	}
	return &Reader{
		br:     br,
		limits: limits.normalized(),
	}
}

// Buffered returns the number of unread bytes currently buffered in the reader.
// Servers use this to batch flushes safely for pipelined commands.
func (r *Reader) Buffered() int {
	return r.br.Buffered()
}

// ReadValue reads a single RESP2 Value from the stream.
func (r *Reader) ReadValue() (Value, error) {
	st := &readState{remaining: r.limits.MaxRequestBytes}
	return r.readValue(st, 0)
}

// ReadCommand reads a RESP2 command frame (a non-empty array of non-null bulk
// strings) and returns the command name and its binary-safe arguments.
func (r *Reader) ReadCommand() (string, [][]byte, error) {
	val, err := r.ReadValue()
	if err != nil {
		return "", nil, err
	}
	if val.Type != TypeArray || val.Null {
		return "", nil, newProtocolError(ErrInvalidCommand, "expected non-null RESP2 array")
	}
	if len(val.Array) == 0 {
		return "", nil, newProtocolError(ErrInvalidCommand, "command array must not be empty")
	}

	parts := make([][]byte, len(val.Array))
	for i, elem := range val.Array {
		if elem.Type != TypeBulkString || elem.Null {
			return "", nil, newProtocolError(ErrInvalidCommand, fmt.Sprintf("argument %d must be a non-null bulk string", i))
		}
		parts[i] = elem.Bulk
	}
	return string(parts[0]), parts[1:], nil
}

type readState struct {
	remaining int
}

func (s *readState) consume(n int) error {
	if n > s.remaining {
		return newProtocolError(ErrRequestTooLarge, "request byte limit exceeded")
	}
	s.remaining -= n
	return nil
}

func (r *Reader) readValue(st *readState, depth int) (Value, error) {
	if err := st.consume(1); err != nil {
		return Value{}, err
	}
	prefix, err := r.br.ReadByte()
	if err != nil {
		return Value{}, err
	}

	switch Type(prefix) {
	case TypeSimpleString:
		line, err := r.readCRLFLine(st)
		if err != nil {
			return Value{}, err
		}
		return Value{Type: TypeSimpleString, Str: string(line)}, nil

	case TypeError:
		line, err := r.readCRLFLine(st)
		if err != nil {
			return Value{}, err
		}
		return Value{Type: TypeError, Str: string(line)}, nil

	case TypeInteger:
		line, err := r.readCRLFLine(st)
		if err != nil {
			return Value{}, err
		}
		n, err := parseStrictInt64(line)
		if err != nil {
			return Value{}, newProtocolError(ErrInvalidInteger, err.Error())
		}
		return Value{Type: TypeInteger, Int: n}, nil

	case TypeBulkString:
		return r.readBulkString(st)

	case TypeArray:
		return r.readArray(st, depth)

	default:
		return Value{}, newProtocolError(ErrInvalidPrefix, fmt.Sprintf("got byte 0x%02x", prefix))
	}
}

func (r *Reader) readBulkString(st *readState) (Value, error) {
	line, err := r.readCRLFLine(st)
	if err != nil {
		return Value{}, err
	}

	length, err := parseStrictLength(line)
	if err != nil {
		return Value{}, err
	}
	if length == -1 {
		return NullBulkString(), nil
	}
	if length < -1 {
		return Value{}, newProtocolError(ErrInvalidLength, fmt.Sprintf("bulk length %d", length))
	}
	if length > int64(r.limits.MaxBulkBytes) {
		return Value{}, newProtocolError(ErrBulkTooLarge, fmt.Sprintf("length %d > max %d", length, r.limits.MaxBulkBytes))
	}

	// Enforce total request limit before allocating the payload slice.
	need := length + 2
	if need > int64(st.remaining) {
		return Value{}, newProtocolError(ErrRequestTooLarge, fmt.Sprintf("bulk payload (%d bytes) exceeds remaining budget (%d)", need, st.remaining))
	}
	st.remaining -= int(need)

	buf := make([]byte, int(length))
	if length > 0 {
		if _, err := io.ReadFull(r.br, buf); err != nil {
			return Value{}, err
		}
	}

	var crlf [2]byte
	if _, err := io.ReadFull(r.br, crlf[:]); err != nil {
		return Value{}, err
	}
	if crlf[0] != '\r' || crlf[1] != '\n' {
		return Value{}, newProtocolError(ErrInvalidLineEnding, "missing CRLF after bulk string payload")
	}

	return Value{Type: TypeBulkString, Bulk: buf}, nil
}

func (r *Reader) readArray(st *readState, depth int) (Value, error) {
	line, err := r.readCRLFLine(st)
	if err != nil {
		return Value{}, err
	}

	count, err := parseStrictLength(line)
	if err != nil {
		return Value{}, err
	}
	if count == -1 {
		return NullArray(), nil
	}
	if count < -1 {
		return Value{}, newProtocolError(ErrInvalidLength, fmt.Sprintf("array length %d", count))
	}
	if count > int64(r.limits.MaxArrayElements) {
		return Value{}, newProtocolError(ErrArrayTooLarge, fmt.Sprintf("count %d > max %d", count, r.limits.MaxArrayElements))
	}
	if count == 0 {
		return Value{Type: TypeArray, Array: []Value{}}, nil
	}
	if depth+1 > r.limits.MaxNestingDepth {
		return Value{}, newProtocolError(ErrNestingTooDeep, fmt.Sprintf("depth %d > max %d", depth+1, r.limits.MaxNestingDepth))
	}
	// Every RESP2 element requires at least 3 bytes on the wire (e.g., "+\r\n").
	if count*3 > int64(st.remaining) {
		return Value{}, newProtocolError(ErrRequestTooLarge, fmt.Sprintf("array of %d elements cannot fit in remaining budget (%d)", count, st.remaining))
	}

	items := make([]Value, int(count))
	for i := 0; i < int(count); i++ {
		elem, err := r.readValue(st, depth+1)
		if err != nil {
			return Value{}, err
		}
		items[i] = elem
	}

	return Value{Type: TypeArray, Array: items}, nil
}

func (r *Reader) readCRLFLine(st *readState) ([]byte, error) {
	var stack [64]byte
	var line []byte
	stackLen := 0
	for {
		if err := st.consume(1); err != nil {
			return nil, err
		}
		b, err := r.br.ReadByte()
		if err != nil {
			return nil, err
		}
		if b == '\n' {
			return nil, newProtocolError(ErrInvalidLineEnding, "bare LF without preceding CR")
		}
		if b == '\r' {
			if err := st.consume(1); err != nil {
				return nil, err
			}
			next, err := r.br.ReadByte()
			if err != nil {
				return nil, err
			}
			if next != '\n' {
				return nil, newProtocolError(ErrInvalidLineEnding, "CR not followed by LF")
			}
			if line == nil {
				return stack[:stackLen], nil
			}
			return line, nil
		}
		if line == nil {
			if stackLen < len(stack) {
				stack[stackLen] = b
				stackLen++
				continue
			}
			line = make([]byte, stackLen, stackLen*2)
			copy(line, stack[:stackLen])
		}
		line = append(line, b)
	}
}

func parseStrictLength(b []byte) (int64, error) {
	if len(b) == 0 {
		return 0, newProtocolError(ErrInvalidLength, "empty length")
	}
	if len(b) == 2 && b[0] == '-' && b[1] == '1' {
		return -1, nil
	}
	if b[0] == '-' {
		return 0, newProtocolError(ErrInvalidLength, fmt.Sprintf("negative length %q", b))
	}
	for _, ch := range b {
		if ch < '0' || ch > '9' {
			return 0, newProtocolError(ErrInvalidLength, fmt.Sprintf("non-digit length %q", b))
		}
	}
	n, err := strconv.ParseInt(string(b), 10, 64)
	if err != nil {
		return 0, newProtocolError(ErrInvalidLength, fmt.Sprintf("length out of range %q", b))
	}
	return n, nil
}

func parseStrictInt64(b []byte) (int64, error) {
	if len(b) == 0 {
		return 0, fmt.Errorf("empty integer")
	}
	start := 0
	if b[0] == '-' {
		if len(b) == 1 {
			return 0, fmt.Errorf("invalid integer %q", b)
		}
		start = 1
	}
	for i := start; i < len(b); i++ {
		if b[i] < '0' || b[i] > '9' {
			return 0, fmt.Errorf("invalid integer %q", b)
		}
	}
	n, err := strconv.ParseInt(string(b), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("integer out of range %q", b)
	}
	return n, nil
}
