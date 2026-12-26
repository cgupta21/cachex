package protocol

import (
	"bytes"
	"errors"
	"io"
	"math"
	"reflect"
	"strings"
	"testing"
)

type oneByteReader struct {
	data []byte
	pos  int
}

func (r *oneByteReader) Read(p []byte) (int, error) {
	if r.pos >= len(r.data) {
		return 0, io.EOF
	}
	p[0] = r.data[r.pos]
	r.pos++
	return 1, nil
}

func TestRoundTripValues(t *testing.T) {
	values := []Value{
		SimpleString("OK"),
		SimpleString("PONG"),
		ErrorValue("ERR something went wrong"),
		Integer(0),
		Integer(42),
		Integer(-99),
		Integer(math.MaxInt64),
		Integer(math.MinInt64),
		BulkString([]byte{}),
		BulkString([]byte("hello\x00world\r\n\xff\xfe")),
		NullBulkString(),
		Array([]Value{}),
		NullArray(),
		Array([]Value{
			BulkString([]byte("k1")),
			NullBulkString(),
			Integer(7),
			Array([]Value{SimpleString("nested")}),
		}),
	}

	var buf bytes.Buffer
	w := NewWriter(&buf)
	for _, v := range values {
		if err := w.WriteValue(v); err != nil {
			t.Fatalf("WriteValue(%+v): %v", v, err)
		}
	}
	if err := w.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	r := NewReader(&buf, DefaultLimits())
	for i, want := range values {
		got, err := r.ReadValue()
		if err != nil {
			t.Fatalf("ReadValue[%d]: %v", i, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("round-trip mismatch at %d:\n got: %+v\nwant: %+v", i, got, want)
		}
	}
}

func TestFragmentedAndPipelinedCommands(t *testing.T) {
	var wire bytes.Buffer
	w := NewWriter(&wire)
	_ = w.WriteCommand("SET", []byte("k\x00"), []byte("v\r\n\xff"))
	_ = w.WriteCommand("GET", []byte("k\x00"))
	_ = w.WriteCommand("PING")
	if err := w.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	// Deliver exactly 1 byte per Read call to simulate extreme fragmentation.
	r := NewReader(&oneByteReader{data: wire.Bytes()}, DefaultLimits())

	name, args, err := r.ReadCommand()
	if err != nil || name != "SET" || !bytes.Equal(args[0], []byte("k\x00")) || !bytes.Equal(args[1], []byte("v\r\n\xff")) {
		t.Fatalf("command 1 mismatch: name=%q args=%x err=%v", name, args, err)
	}

	name, args, err = r.ReadCommand()
	if err != nil || name != "GET" || !bytes.Equal(args[0], []byte("k\x00")) {
		t.Fatalf("command 2 mismatch: name=%q args=%x err=%v", name, args, err)
	}

	name, args, err = r.ReadCommand()
	if err != nil || name != "PING" || len(args) != 0 {
		t.Fatalf("command 3 mismatch: name=%q args=%x err=%v", name, args, err)
	}
}

func TestMalformedInputs(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want error
	}{
		{name: "bad prefix", raw: "?hello\r\n", want: ErrInvalidPrefix},
		{name: "bare lf", raw: "+OK\n", want: ErrInvalidLineEnding},
		{name: "cr without lf", raw: "+OK\rX", want: ErrInvalidLineEnding},
		{name: "empty bulk length", raw: "$\r\n", want: ErrInvalidLength},
		{name: "negative bulk length", raw: "$-2\r\n", want: ErrInvalidLength},
		{name: "non-digit bulk length", raw: "$abc\r\n", want: ErrInvalidLength},
		{name: "missing crlf after bulk", raw: "$3\r\nabcXX", want: ErrInvalidLineEnding},
		{name: "negative array length", raw: "*-2\r\n", want: ErrInvalidLength},
		{name: "bad integer", raw: ":12x\r\n", want: ErrInvalidInteger},
		{name: "integer overflow", raw: ":9223372036854775808\r\n", want: ErrInvalidInteger},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := NewReader(strings.NewReader(tc.raw), DefaultLimits())
			_, err := r.ReadValue()
			if !errors.Is(err, tc.want) {
				t.Fatalf("input %q: expected %v, got %v", tc.raw, tc.want, err)
			}
		})
	}
}

func TestInvalidCommandFrames(t *testing.T) {
	frames := []string{
		"+PING\r\n",
		"*-1\r\n",
		"*0\r\n",
		"*1\r\n:123\r\n",
		"*2\r\n$3\r\nGET\r\n$-1\r\n",
	}

	for _, raw := range frames {
		r := NewReader(strings.NewReader(raw), DefaultLimits())
		_, _, err := r.ReadCommand()
		if !errors.Is(err, ErrInvalidCommand) {
			t.Fatalf("frame %q: expected ErrInvalidCommand, got %v", raw, err)
		}
	}
}

func TestLimitsEnforcedBeforeAllocation(t *testing.T) {
	limits := Limits{
		MaxRequestBytes:  32,
		MaxBulkBytes:     10,
		MaxArrayElements: 4,
		MaxNestingDepth:  2,
	}

	t.Run("bulk too large", func(t *testing.T) {
		r := NewReader(strings.NewReader("$999999999\r\n"), limits)
		_, err := r.ReadValue()
		if !errors.Is(err, ErrBulkTooLarge) {
			t.Fatalf("expected ErrBulkTooLarge, got %v", err)
		}
	})

	t.Run("array too large", func(t *testing.T) {
		r := NewReader(strings.NewReader("*999999999\r\n"), limits)
		_, err := r.ReadValue()
		if !errors.Is(err, ErrArrayTooLarge) {
			t.Fatalf("expected ErrArrayTooLarge, got %v", err)
		}
	})

	t.Run("request too large before bulk alloc", func(t *testing.T) {
		small := limits
		small.MaxRequestBytes = 10
		small.MaxBulkBytes = 100
		r := NewReader(strings.NewReader("$20\r\n"), small)
		_, err := r.ReadValue()
		if !errors.Is(err, ErrRequestTooLarge) {
			t.Fatalf("expected ErrRequestTooLarge, got %v", err)
		}
	})

	t.Run("request too large impossible array count", func(t *testing.T) {
		small := Limits{
			MaxRequestBytes:  10,
			MaxBulkBytes:     10,
			MaxArrayElements: 100,
			MaxNestingDepth:  4,
		}
		r := NewReader(strings.NewReader("*10\r\n"), small)
		_, err := r.ReadValue()
		if !errors.Is(err, ErrRequestTooLarge) {
			t.Fatalf("expected ErrRequestTooLarge, got %v", err)
		}
	})

	t.Run("nesting too deep", func(t *testing.T) {
		raw := "*1\r\n*1\r\n*1\r\n+OK\r\n"
		r := NewReader(strings.NewReader(raw), limits)
		_, err := r.ReadValue()
		if !errors.Is(err, ErrNestingTooDeep) {
			t.Fatalf("expected ErrNestingTooDeep, got %v", err)
		}
	})
}

func TestWriterRejectsHeaderCRLF(t *testing.T) {
	var buf bytes.Buffer
	w := NewWriter(&buf)
	if err := w.WriteValue(SimpleString("OK\r\nINJECTED")); !errors.Is(err, ErrInvalidHeader) {
		t.Fatalf("expected ErrInvalidHeader for simple string, got %v", err)
	}
	if err := w.WriteValue(ErrorValue("ERR bad\nline")); !errors.Is(err, ErrInvalidHeader) {
		t.Fatalf("expected ErrInvalidHeader for error string, got %v", err)
	}
}

func FuzzReadValue(f *testing.F) {
	seeds := []string{
		"+OK\r\n",
		"-ERR fail\r\n",
		":123\r\n",
		"$-1\r\n",
		"$5\r\nhello\r\n",
		"*2\r\n$3\r\nGET\r\n$3\r\nfoo\r\n",
		"*-1\r\n",
	}
	for _, s := range seeds {
		f.Add([]byte(s))
	}

	limits := Limits{
		MaxRequestBytes:  1024,
		MaxBulkBytes:     256,
		MaxArrayElements: 32,
		MaxNestingDepth:  4,
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		r := NewReader(bytes.NewReader(data), limits)
		_, _ = r.ReadValue()
	})
}

func FuzzBulkRoundTrip(f *testing.F) {
	f.Add([]byte("hello"))
	f.Add([]byte{0x00, '\r', '\n', 0xff})

	f.Fuzz(func(t *testing.T, data []byte) {
		var buf bytes.Buffer
		w := NewWriter(&buf)
		if err := w.WriteValue(BulkString(data)); err != nil {
			t.Fatalf("WriteValue: %v", err)
		}
		if err := w.Flush(); err != nil {
			t.Fatalf("Flush: %v", err)
		}

		limits := Limits{
			MaxRequestBytes:  len(data) + 64,
			MaxBulkBytes:     len(data) + 1,
			MaxArrayElements: 16,
			MaxNestingDepth:  4,
		}
		r := NewReader(&buf, limits)
		got, err := r.ReadValue()
		if err != nil {
			t.Fatalf("ReadValue: %v", err)
		}
		if got.Type != TypeBulkString || got.Null || !bytes.Equal(got.Bulk, data) {
			t.Fatalf("round-trip mismatch: got %+v, want %x", got, data)
		}
	})
}

func BenchmarkReadCommand(b *testing.B) {
	var wire bytes.Buffer
	w := NewWriter(&wire)
	_ = w.WriteCommand("SET", []byte("key"), []byte("value"))
	_ = w.Flush()
	raw := wire.Bytes()
	limits := DefaultLimits()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		r := NewReader(bytes.NewReader(raw), limits)
		_, _, _ = r.ReadCommand()
	}
}

func BenchmarkWriteValue(b *testing.B) {
	var buf bytes.Buffer
	w := NewWriter(&buf)
	val := BulkString([]byte("benchmark-value"))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		buf.Reset()
		_ = w.WriteValue(val)
		_ = w.Flush()
	}
}

func BenchmarkRoundTripSet(b *testing.B) {
	var buf bytes.Buffer
	w := NewWriter(&buf)
	limits := DefaultLimits()
	key := []byte("bench-key")
	val := []byte("bench-value")
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		buf.Reset()
		_ = w.WriteCommand("SET", key, val)
		_ = w.Flush()
		r := NewReader(&buf, limits)
		_, _, _ = r.ReadCommand()
	}
}
