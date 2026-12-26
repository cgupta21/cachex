package engine

// ResultKind identifies the logical type of a command result independent of
// any future wire protocol encoding.
type ResultKind uint8

const (
	KindNull ResultKind = iota
	KindSimpleString
	KindBulkString
	KindInteger
	KindArray
)

// String returns a human-readable name for the ResultKind.
func (k ResultKind) String() string {
	switch k {
	case KindNull:
		return "null"
	case KindSimpleString:
		return "simple_string"
	case KindBulkString:
		return "bulk_string"
	case KindInteger:
		return "integer"
	case KindArray:
		return "array"
	default:
		return "unknown"
	}
}

// Result represents the typed outcome of executing a command.
type Result struct {
	Kind  ResultKind
	Str   string
	Bytes []byte
	Int   int64
	Array []Result
}

// OKResult returns the standard simple-string "OK" result.
func OKResult() Result {
	return SimpleString("OK")
}

// SimpleString constructs a short status string result.
func SimpleString(s string) Result {
	return Result{
		Kind: KindSimpleString,
		Str:  s,
	}
}

// BulkString constructs a binary-safe byte slice result with a defensive copy.
func BulkString(b []byte) Result {
	var copied []byte
	if b != nil {
		copied = make([]byte, len(b))
		copy(copied, b)
	}
	return Result{
		Kind:  KindBulkString,
		Bytes: copied,
	}
}

// NullResult constructs a null (missing value) result.
func NullResult() Result {
	return Result{Kind: KindNull}
}

// Integer constructs a signed 64-bit integer result.
func Integer(n int64) Result {
	return Result{
		Kind: KindInteger,
		Int:  n,
	}
}

// ArrayResult constructs an array result holding a copy of the items slice.
func ArrayResult(items []Result) Result {
	var copied []Result
	if items != nil {
		copied = make([]Result, len(items))
		copy(copied, items)
	}
	return Result{
		Kind:  KindArray,
		Array: copied,
	}
}
