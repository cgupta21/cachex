package server

import (
	"errors"
	"strings"

	"cachex/internal/engine"
	"cachex/internal/protocol"
)

// ResultToValue maps an engine.Result to its RESP2 wire representation.
func ResultToValue(res engine.Result) protocol.Value {
	switch res.Kind {
	case engine.KindNull:
		return protocol.NullBulkString()
	case engine.KindSimpleString:
		return protocol.SimpleString(sanitizeHeader(res.Str))
	case engine.KindBulkString:
		return protocol.BulkString(res.Bytes)
	case engine.KindInteger:
		return protocol.Integer(res.Int)
	case engine.KindArray:
		items := make([]protocol.Value, len(res.Array))
		for i, item := range res.Array {
			items[i] = ResultToValue(item)
		}
		return protocol.Array(items)
	default:
		return protocol.ErrorValue("ERR unsupported result type")
	}
}

// ErrorToValue maps an engine error to a RESP2 error frame with a Redis-style
// prefix and sanitized single-line message.
func ErrorToValue(err error) protocol.Value {
	if err == nil {
		return protocol.ErrorValue("ERR unknown error")
	}

	var cmdErr *engine.CommandError
	if errors.As(err, &cmdErr) {
		msg := sanitizeHeader(cmdErr.Message)
		if cmdErr.Code == engine.CodeWrongType {
			return protocol.ErrorValue("WRONGTYPE " + msg)
		}
		if cmdErr.Code == engine.CodeOOM {
			return protocol.ErrorValue(msg)
		}
		return protocol.ErrorValue("ERR " + msg)
	}

	return protocol.ErrorValue("ERR " + sanitizeHeader(err.Error()))
}

func sanitizeHeader(s string) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return s
}
