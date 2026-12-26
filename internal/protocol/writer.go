package protocol

import (
	"bufio"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// Writer encodes RESP2 values and commands onto an io.Writer.
type Writer struct {
	bw *bufio.Writer
}

// NewWriter creates a RESP2 Writer wrapping w.
func NewWriter(w io.Writer) *Writer {
	bw, ok := w.(*bufio.Writer)
	if !ok {
		bw = bufio.NewWriter(w)
	}
	return &Writer{bw: bw}
}

// Flush writes any buffered data to the underlying writer.
func (w *Writer) Flush() error {
	return w.bw.Flush()
}

// WriteCommand encodes a command name and binary-safe arguments as a RESP2
// array of bulk strings.
func (w *Writer) WriteCommand(name string, args ...[]byte) error {
	items := make([]Value, 1+len(args))
	items[0] = Value{Type: TypeBulkString, Bulk: []byte(name)}
	for i, arg := range args {
		items[i+1] = Value{Type: TypeBulkString, Bulk: arg}
	}
	return w.WriteValue(Value{Type: TypeArray, Array: items})
}

// WriteValue encodes a single RESP2 Value without flushing.
func (w *Writer) WriteValue(v Value) error {
	switch v.Type {
	case TypeSimpleString:
		return w.writeHeaderLine('+', v.Str)

	case TypeError:
		return w.writeHeaderLine('-', v.Str)

	case TypeInteger:
		if err := w.bw.WriteByte(':'); err != nil {
			return err
		}
		if _, err := w.bw.WriteString(strconv.FormatInt(v.Int, 10)); err != nil {
			return err
		}
		_, err := w.bw.WriteString("\r\n")
		return err

	case TypeBulkString:
		if v.Null {
			_, err := w.bw.WriteString("$-1\r\n")
			return err
		}
		if err := w.bw.WriteByte('$'); err != nil {
			return err
		}
		if _, err := w.bw.WriteString(strconv.Itoa(len(v.Bulk))); err != nil {
			return err
		}
		if _, err := w.bw.WriteString("\r\n"); err != nil {
			return err
		}
		if len(v.Bulk) > 0 {
			if _, err := w.bw.Write(v.Bulk); err != nil {
				return err
			}
		}
		_, err := w.bw.WriteString("\r\n")
		return err

	case TypeArray:
		if v.Null {
			_, err := w.bw.WriteString("*-1\r\n")
			return err
		}
		if err := w.bw.WriteByte('*'); err != nil {
			return err
		}
		if _, err := w.bw.WriteString(strconv.Itoa(len(v.Array))); err != nil {
			return err
		}
		if _, err := w.bw.WriteString("\r\n"); err != nil {
			return err
		}
		for _, elem := range v.Array {
			if err := w.WriteValue(elem); err != nil {
				return err
			}
		}
		return nil

	default:
		return newProtocolError(ErrInvalidPrefix, fmt.Sprintf("cannot encode type 0x%02x", v.Type))
	}
}

func (w *Writer) writeHeaderLine(prefix byte, s string) error {
	if strings.ContainsAny(s, "\r\n") {
		return newProtocolError(ErrInvalidHeader, "header contains CR or LF")
	}
	if err := w.bw.WriteByte(prefix); err != nil {
		return err
	}
	if _, err := w.bw.WriteString(s); err != nil {
		return err
	}
	_, err := w.bw.WriteString("\r\n")
	return err
}
