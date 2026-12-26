package protocol

import (
	"errors"
	"fmt"
)

// Type identifies the RESP2 wire type prefix byte.
type Type byte

const (
	TypeSimpleString Type = '+'
	TypeError        Type = '-'
	TypeInteger      Type = ':'
	TypeBulkString   Type = '$'
	TypeArray        Type = '*'
)

const (
	DefaultMaxRequestBytes  = 1 << 20
	DefaultMaxBulkBytes     = 512 << 10
	DefaultMaxArrayElements = 1024
	DefaultMaxNestingDepth  = 8
)

// Sentinel errors returned as the underlying cause of ProtocolError values.
var (
	ErrProtocol          = errors.New("protocol error")
	ErrRequestTooLarge   = errors.New("request exceeds max_request_bytes")
	ErrBulkTooLarge      = errors.New("bulk string exceeds max_bulk_bytes")
	ErrArrayTooLarge     = errors.New("array exceeds max_array_elements")
	ErrNestingTooDeep    = errors.New("array nesting exceeds max_nesting_depth")
	ErrInvalidPrefix     = errors.New("invalid RESP2 type prefix")
	ErrInvalidLineEnding = errors.New("invalid RESP2 CRLF line ending")
	ErrInvalidLength     = errors.New("invalid RESP2 length")
	ErrInvalidInteger    = errors.New("invalid RESP2 integer")
	ErrInvalidCommand    = errors.New("invalid command frame")
	ErrInvalidHeader     = errors.New("simple string or error must not contain CR or LF")
)

// ProtocolError wraps a sentinel error with contextual detail.
type ProtocolError struct {
	Cause   error
	Message string
}

// Error implements the error interface.
func (e *ProtocolError) Error() string {
	if e.Message == "" {
		return e.Cause.Error()
	}
	return fmt.Sprintf("%s: %s", e.Cause.Error(), e.Message)
}

// Unwrap returns the underlying sentinel error for errors.Is matching.
func (e *ProtocolError) Unwrap() error {
	return e.Cause
}

func newProtocolError(cause error, msg string) error {
	return &ProtocolError{
		Cause:   cause,
		Message: msg,
	}
}

// Limits configures pre-allocation resource bounds for RESP2 decoding.
type Limits struct {
	MaxRequestBytes  int
	MaxBulkBytes     int
	MaxArrayElements int
	MaxNestingDepth  int
}

// DefaultLimits returns conservative default RESP2 decoding limits.
func DefaultLimits() Limits {
	return Limits{
		MaxRequestBytes:  DefaultMaxRequestBytes,
		MaxBulkBytes:     DefaultMaxBulkBytes,
		MaxArrayElements: DefaultMaxArrayElements,
		MaxNestingDepth:  DefaultMaxNestingDepth,
	}
}

func (l Limits) normalized() Limits {
	if l.MaxRequestBytes <= 0 {
		l.MaxRequestBytes = DefaultMaxRequestBytes
	}
	if l.MaxBulkBytes <= 0 {
		l.MaxBulkBytes = DefaultMaxBulkBytes
	}
	if l.MaxArrayElements <= 0 {
		l.MaxArrayElements = DefaultMaxArrayElements
	}
	if l.MaxNestingDepth <= 0 {
		l.MaxNestingDepth = DefaultMaxNestingDepth
	}
	return l
}

// Value represents a decoded or encoded RESP2 frame.
type Value struct {
	Type  Type
	Str   string
	Int   int64
	Bulk  []byte
	Array []Value
	Null  bool
}

// SimpleString constructs a RESP2 simple string (+).
func SimpleString(s string) Value {
	return Value{Type: TypeSimpleString, Str: s}
}

// ErrorValue constructs a RESP2 error (-).
func ErrorValue(msg string) Value {
	return Value{Type: TypeError, Str: msg}
}

// Integer constructs a RESP2 integer (:).
func Integer(n int64) Value {
	return Value{Type: TypeInteger, Int: n}
}

// BulkString constructs a binary-safe RESP2 bulk string ($).
func BulkString(b []byte) Value {
	copied := make([]byte, len(b))
	copy(copied, b)
	return Value{Type: TypeBulkString, Bulk: copied}
}

// NullBulkString constructs a RESP2 null bulk string ($-1\r\n).
func NullBulkString() Value {
	return Value{Type: TypeBulkString, Null: true}
}

// Array constructs a RESP2 array (*).
func Array(items []Value) Value {
	copied := make([]Value, len(items))
	copy(copied, items)
	return Value{Type: TypeArray, Array: copied}
}

// NullArray constructs a RESP2 null array (*-1\r\n).
func NullArray() Value {
	return Value{Type: TypeArray, Null: true}
}
