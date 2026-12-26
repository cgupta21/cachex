package engine

import (
	"bytes"
	"errors"
	"math"
	"reflect"
	"strconv"
	"sync"
	"testing"

	"cachex/internal/storage"
)

func b(s string) []byte { return []byte(s) }

func newTestEngine() *Engine {
	return NewEngine(storage.NewMemoryStore())
}

func assertCommandError(t *testing.T, err error, wantCode ErrorCode, wantSentinel error) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error %s, got nil", wantCode)
	}
	var cmdErr *CommandError
	if !errors.As(err, &cmdErr) {
		t.Fatalf("expected *CommandError, got %T (%v)", err, err)
	}
	if cmdErr.Code != wantCode {
		t.Fatalf("expected error code %s, got %s (%v)", wantCode, cmdErr.Code, err)
	}
	if wantSentinel != nil && !errors.Is(err, wantSentinel) {
		t.Fatalf("expected errors.Is(%v, %v) to be true", err, wantSentinel)
	}
}

func TestPingAndEcho(t *testing.T) {
	eng := newTestEngine()

	res, err := eng.Execute("ping", nil)
	if err != nil {
		t.Fatalf("PING failed: %v", err)
	}
	if res.Kind != KindSimpleString || res.Str != "PONG" {
		t.Fatalf("unexpected PING result: %+v", res)
	}

	payload := []byte("hi\x00world\xff")
	res, err = eng.Execute("PiNg", [][]byte{payload})
	if err != nil {
		t.Fatalf("PING with arg failed: %v", err)
	}
	if res.Kind != KindBulkString || !bytes.Equal(res.Bytes, payload) {
		t.Fatalf("unexpected PING arg result: %+v", res)
	}

	res, err = eng.Execute("echo", [][]byte{payload})
	if err != nil {
		t.Fatalf("ECHO failed: %v", err)
	}
	if res.Kind != KindBulkString || !bytes.Equal(res.Bytes, payload) {
		t.Fatalf("unexpected ECHO result: %+v", res)
	}

	// Mutating ECHO result must not affect original slice.
	res.Bytes[0] = 'X'
	if payload[0] == 'X' {
		t.Fatal("ECHO result did not defensively copy bytes")
	}
}

func TestSetGetDelExistsTypeDBSizeFlushDB(t *testing.T) {
	eng := newTestEngine()

	if res, err := eng.Execute("GET", [][]byte{b("missing")}); err != nil || res.Kind != KindNull {
		t.Fatalf("expected null for missing GET, got res=%+v err=%v", res, err)
	}
	if res, err := eng.Execute("TYPE", [][]byte{b("missing")}); err != nil || res.Str != "none" {
		t.Fatalf("expected none for missing TYPE, got res=%+v err=%v", res, err)
	}

	// Binary-safe key and value.
	key := []byte("k\x00\xff")
	val := []byte("v\x00\xfe\x80")
	if res, err := eng.Execute("sEt", [][]byte{key, val}); err != nil || res.Str != "OK" {
		t.Fatalf("SET failed: res=%+v err=%v", res, err)
	}

	if res, err := eng.Execute("gEt", [][]byte{key}); err != nil || res.Kind != KindBulkString || !bytes.Equal(res.Bytes, val) {
		t.Fatalf("GET failed: res=%+v err=%v", res, err)
	}
	if res, err := eng.Execute("TYPE", [][]byte{key}); err != nil || res.Str != "string" {
		t.Fatalf("TYPE failed: res=%+v err=%v", res, err)
	}
	if res, err := eng.Execute("EXISTS", [][]byte{key, key, b("missing")}); err != nil || res.Int != 2 {
		t.Fatalf("EXISTS failed: res=%+v err=%v", res, err)
	}
	if res, err := eng.Execute("DBSIZE", nil); err != nil || res.Int != 1 {
		t.Fatalf("DBSIZE failed: res=%+v err=%v", res, err)
	}

	if res, err := eng.Execute("DEL", [][]byte{key, b("missing")}); err != nil || res.Int != 1 {
		t.Fatalf("DEL failed: res=%+v err=%v", res, err)
	}
	if res, err := eng.Execute("DBSIZE", nil); err != nil || res.Int != 0 {
		t.Fatalf("DBSIZE after DEL failed: res=%+v err=%v", res, err)
	}

	_, _ = eng.Execute("SET", [][]byte{b("a"), b("1")})
	_, _ = eng.Execute("SET", [][]byte{b("b"), b("2")})
	if res, err := eng.Execute("FLUSHDB", nil); err != nil || res.Str != "OK" {
		t.Fatalf("FLUSHDB failed: res=%+v err=%v", res, err)
	}
	if res, err := eng.Execute("DBSIZE", nil); err != nil || res.Int != 0 {
		t.Fatalf("DBSIZE after FLUSHDB failed: res=%+v err=%v", res, err)
	}
}

func TestMSetAndMGet(t *testing.T) {
	eng := newTestEngine()

	// Odd number of arguments must fail without partial writes.
	_, err := eng.Execute("MSET", [][]byte{b("a"), b("1"), b("b")})
	assertCommandError(t, err, CodeWrongArity, ErrWrongArity)
	if res, _ := eng.Execute("DBSIZE", nil); res.Int != 0 {
		t.Fatalf("expected failed MSET to leave DB empty, got size %d", res.Int)
	}

	res, err := eng.Execute("mset", [][]byte{b("k1"), b("v1"), b("k2"), b("v2"), b("k1"), b("v1-new")})
	if err != nil || res.Str != "OK" {
		t.Fatalf("MSET failed: res=%+v err=%v", res, err)
	}

	res, err = eng.Execute("mget", [][]byte{b("k1"), b("missing"), b("k2")})
	if err != nil || res.Kind != KindArray || len(res.Array) != 3 {
		t.Fatalf("MGET failed: res=%+v err=%v", res, err)
	}
	if res.Array[0].Kind != KindBulkString || string(res.Array[0].Bytes) != "v1-new" {
		t.Fatalf("unexpected MGET[0]: %+v", res.Array[0])
	}
	if res.Array[1].Kind != KindNull {
		t.Fatalf("unexpected MGET[1]: %+v", res.Array[1])
	}
	if res.Array[2].Kind != KindBulkString || string(res.Array[2].Bytes) != "v2" {
		t.Fatalf("unexpected MGET[2]: %+v", res.Array[2])
	}
}

func TestIncrAndDecrBoundaries(t *testing.T) {
	eng := newTestEngine()

	// Missing keys start from 0.
	if res, err := eng.Execute("INCR", [][]byte{b("c1")}); err != nil || res.Int != 1 {
		t.Fatalf("INCR missing failed: res=%+v err=%v", res, err)
	}
	if res, err := eng.Execute("DECR", [][]byte{b("c2")}); err != nil || res.Int != -1 {
		t.Fatalf("DECR missing failed: res=%+v err=%v", res, err)
	}

	// MaxInt64 overflow check.
	maxStr := strconv.FormatInt(math.MaxInt64, 10)
	_, _ = eng.Execute("SET", [][]byte{b("max"), b(maxStr)})
	_, err := eng.Execute("INCR", [][]byte{b("max")})
	assertCommandError(t, err, CodeIntegerOverflow, ErrIntegerOverflow)
	if res, _ := eng.Execute("GET", [][]byte{b("max")}); string(res.Bytes) != maxStr {
		t.Fatalf("overflow mutated value: got %q", res.Bytes)
	}

	// MinInt64 underflow check.
	minStr := strconv.FormatInt(math.MinInt64, 10)
	_, _ = eng.Execute("SET", [][]byte{b("min"), b(minStr)})
	_, err = eng.Execute("DECR", [][]byte{b("min")})
	assertCommandError(t, err, CodeIntegerOverflow, ErrIntegerOverflow)
	if res, _ := eng.Execute("GET", [][]byte{b("min")}); string(res.Bytes) != minStr {
		t.Fatalf("underflow mutated value: got %q", res.Bytes)
	}

	// Valid increment from MinInt64 and decrement from MaxInt64.
	if res, err := eng.Execute("INCR", [][]byte{b("min")}); err != nil || res.Int != math.MinInt64+1 {
		t.Fatalf("INCR from MinInt64 failed: res=%+v err=%v", res, err)
	}
	if res, err := eng.Execute("DECR", [][]byte{b("max")}); err != nil || res.Int != math.MaxInt64-1 {
		t.Fatalf("DECR from MaxInt64 failed: res=%+v err=%v", res, err)
	}

	// Invalid integer representations rejected strictly.
	invalidInts := []string{"", "abc", "12.3", " 10", "10 ", "+10", "-", "9223372036854775808", "-9223372036854775809"}
	for _, s := range invalidInts {
		_, _ = eng.Execute("SET", [][]byte{b("bad"), b(s)})
		_, err := eng.Execute("INCR", [][]byte{b("bad")})
		assertCommandError(t, err, CodeNotInteger, ErrNotInteger)
	}
}

func TestWrongTypeAndArityErrors(t *testing.T) {
	store := storage.NewMemoryStore()
	store.Set("nonstring", storage.Entry{Type: storage.ValueType("list"), Data: []byte("item")})
	eng := NewEngine(store)

	_, err := eng.Execute("GET", [][]byte{b("nonstring")})
	assertCommandError(t, err, CodeWrongType, ErrWrongType)

	_, err = eng.Execute("INCR", [][]byte{b("nonstring")})
	assertCommandError(t, err, CodeWrongType, ErrWrongType)

	// MGET returns null for non-string keys, matching Redis.
	res, err := eng.Execute("MGET", [][]byte{b("nonstring")})
	if err != nil || res.Array[0].Kind != KindNull {
		t.Fatalf("expected MGET non-string to return null, got res=%+v err=%v", res, err)
	}

	_, err = eng.Execute("", nil)
	assertCommandError(t, err, CodeEmptyCommand, ErrEmptyCommand)

	_, err = eng.Execute("NOPE", nil)
	assertCommandError(t, err, CodeUnknownCommand, ErrUnknownCommand)

	// SET rejects invalid option syntax in Phase 05.
	_, err = eng.Execute("SET", [][]byte{b("k"), b("v"), b("BOGUS")})
	assertCommandError(t, err, CodeInvalidArgument, ErrInvalidArgument)

	_, err = eng.Execute("PING", [][]byte{b("a"), b("b")})
	assertCommandError(t, err, CodeWrongArity, ErrWrongArity)

	_, err = eng.Execute("DBSIZE", [][]byte{b("extra")})
	assertCommandError(t, err, CodeWrongArity, ErrWrongArity)
}

func TestConcurrentIncrDecr(t *testing.T) {
	eng := newTestEngine()
	const goroutines = 20
	const iterations = 100

	var wg sync.WaitGroup
	wg.Add(goroutines * 2)
	for g := 0; g < goroutines; g++ {
		go func() {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				if _, err := eng.Execute("INCR", [][]byte{b("shared")}); err != nil {
					t.Errorf("INCR failed: %v", err)
				}
			}
		}()
		go func() {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				if _, err := eng.Execute("DECR", [][]byte{b("shared")}); err != nil {
					t.Errorf("DECR failed: %v", err)
				}
			}
		}()
	}
	wg.Wait()

	res, err := eng.Execute("GET", [][]byte{b("shared")})
	if err != nil {
		t.Fatalf("GET shared failed: %v", err)
	}
	if string(res.Bytes) != "0" {
		t.Fatalf("expected final shared counter 0, got %q", res.Bytes)
	}
}

func TestConcurrentMSetMGetAtomicity(t *testing.T) {
	eng := newTestEngine()
	_, _ = eng.Execute("MSET", [][]byte{b("x"), b("0"), b("y"), b("0")})

	const writers = 8
	const readers = 8
	const iterations = 200

	stop := make(chan struct{})
	var rwg sync.WaitGroup
	rwg.Add(readers)
	for r := 0; r < readers; r++ {
		go func() {
			defer rwg.Done()
			for {
				select {
				case <-stop:
					return
				default:
					res, err := eng.Execute("MGET", [][]byte{b("x"), b("y")})
					if err != nil {
						t.Errorf("MGET failed: %v", err)
						return
					}
					if !bytes.Equal(res.Array[0].Bytes, res.Array[1].Bytes) {
						t.Errorf("torn multi-key read detected: x=%q y=%q", res.Array[0].Bytes, res.Array[1].Bytes)
						return
					}
				}
			}
		}()
	}

	var wwg sync.WaitGroup
	wwg.Add(writers)
	for w := 0; w < writers; w++ {
		go func(id int) {
			defer wwg.Done()
			for i := 0; i < iterations; i++ {
				v := strconv.Itoa(id*iterations + i + 1)
				if _, err := eng.Execute("MSET", [][]byte{b("x"), b(v), b("y"), b(v)}); err != nil {
					t.Errorf("MSET failed: %v", err)
					return
				}
			}
		}(w)
	}
	wwg.Wait()
	close(stop)
	rwg.Wait()
}

func TestRegistryExtensibility(t *testing.T) {
	reg := NewRegistry()
	err := reg.Register(Command{
		Name:    "custom",
		Summary: "Returns hello",
		MinArgs: 0,
		MaxArgs: 0,
		Handler: func(storage.Store, [][]byte) (Result, error) {
			return SimpleString("hello"), nil
		},
	})
	if err != nil {
		t.Fatalf("Register custom failed: %v", err)
	}
	if err := reg.Register(Command{Name: "CUSTOM", Handler: func(storage.Store, [][]byte) (Result, error) { return OKResult(), nil }}); err == nil {
		t.Fatal("expected duplicate registration to fail")
	}

	eng := NewEngineWithRegistry(storage.NewMemoryStore(), reg)
	res, err := eng.Execute("Custom", nil)
	if err != nil || res.Str != "hello" {
		t.Fatalf("custom command failed: res=%+v err=%v", res, err)
	}

	// Verify core engine registers all 54 Phase 02 + Phase 04 + Phase 05 commands.
	core := newTestEngine()
	want := []string{
		"DBSIZE", "DECR", "DEL", "ECHO", "EXISTS", "EXPIRE", "EXPIREAT", "FLUSHDB",
		"GET",
		"HDEL", "HEXISTS", "HGET", "HGETALL", "HINCRBY", "HKEYS", "HLEN", "HSET", "HVALS",
		"INCR",
		"LINDEX", "LLEN", "LPOP", "LPUSH", "LRANGE", "LSET",
		"MGET", "MSET", "PERSIST", "PEXPIRE", "PEXPIREAT", "PING", "PTTL",
		"RPOP", "RPUSH",
		"SADD", "SCARD", "SDIFF", "SET", "SINTER", "SISMEMBER", "SMEMBERS", "SREM", "SUNION",
		"TTL", "TYPE",
		"ZADD", "ZCARD", "ZINCRBY", "ZRANGE", "ZRANK", "ZREM", "ZREVRANGE", "ZREVRANK", "ZSCORE",
	}
	if got := core.Registry().Names(); !reflect.DeepEqual(got, want) {
		t.Fatalf("unexpected registered commands:\n got: %v\nwant: %v", got, want)
	}
}

func FuzzParseStrictInt64(f *testing.F) {
	for _, seed := range []string{"0", "1", "-1", "+1", " 1", "1 ", "-", "9223372036854775807", "-9223372036854775808", "9223372036854775808"} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		n, ok := parseStrictInt64(data)
		if !ok {
			return
		}
		// Must round-trip cleanly against strconv.ParseInt without whitespace or '+'.
		parsed, err := strconv.ParseInt(string(data), 10, 64)
		if err != nil || parsed != n {
			t.Fatalf("parseStrictInt64(%q) returned (%d, true), strconv gave (%d, %v)", data, n, parsed, err)
		}
		if len(data) == 0 || data[0] == '+' {
			t.Fatalf("parseStrictInt64 accepted invalid input %q", data)
		}
	})
}

func FuzzEngineSetGet(f *testing.F) {
	f.Add([]byte("key"), []byte("value"))
	f.Add([]byte("k\x00"), []byte{0xff, 0x00, 0x01})

	eng := newTestEngine()
	f.Fuzz(func(t *testing.T, key, val []byte) {
		if _, err := eng.Execute("SET", [][]byte{key, val}); err != nil {
			t.Fatalf("SET failed: %v", err)
		}
		res, err := eng.Execute("GET", [][]byte{key})
		if err != nil {
			t.Fatalf("GET failed: %v", err)
		}
		if res.Kind != KindBulkString || !bytes.Equal(res.Bytes, val) {
			t.Fatalf("GET mismatch: got %+v, want %x", res, val)
		}
		_, _ = eng.Execute("DEL", [][]byte{key})
	})
}

func BenchmarkEngineSet(b *testing.B) {
	eng := newTestEngine()
	args := [][]byte{[]byte("bench-key"), []byte("bench-value")}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = eng.Execute("SET", args)
	}
}

func BenchmarkEngineGet(b *testing.B) {
	eng := newTestEngine()
	_, _ = eng.Execute("SET", [][]byte{[]byte("bench-key"), []byte("bench-value")})
	args := [][]byte{[]byte("bench-key")}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = eng.Execute("GET", args)
	}
}

func BenchmarkEngineIncr(b *testing.B) {
	eng := newTestEngine()
	args := [][]byte{[]byte("bench-counter")}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = eng.Execute("INCR", args)
	}
}

func BenchmarkEngineMSet(b *testing.B) {
	eng := newTestEngine()
	args := [][]byte{
		[]byte("k1"), []byte("v1"),
		[]byte("k2"), []byte("v2"),
		[]byte("k3"), []byte("v3"),
		[]byte("k4"), []byte("v4"),
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = eng.Execute("MSET", args)
	}
}

func BenchmarkEngineMGet(b *testing.B) {
	eng := newTestEngine()
	_, _ = eng.Execute("MSET", [][]byte{
		[]byte("k1"), []byte("v1"),
		[]byte("k2"), []byte("v2"),
		[]byte("k3"), []byte("v3"),
		[]byte("k4"), []byte("v4"),
	})
	args := [][]byte{[]byte("k1"), []byte("k2"), []byte("k3"), []byte("k4")}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = eng.Execute("MGET", args)
	}
}
