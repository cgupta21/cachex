package engine

import (
	"bytes"
	"math"
	"sort"
	"strconv"
	"sync"
	"testing"
)

func execOK(t *testing.T, eng *Engine, cmd string, args ...string) Result {
	t.Helper()
	raw := make([][]byte, len(args))
	for i, a := range args {
		raw[i] = []byte(a)
	}
	res, err := eng.Execute(cmd, raw)
	if err != nil {
		t.Fatalf("%s %v failed: %v", cmd, args, err)
	}
	return res
}

func resultStringsSorted(res Result) []string {
	out := make([]string, len(res.Array))
	for i, item := range res.Array {
		out[i] = string(item.Bytes)
	}
	sort.Strings(out)
	return out
}

func TestListCommands(t *testing.T) {
	eng := newTestEngine()

	if res := execOK(t, eng, "LLEN", "mylist"); res.Int != 0 {
		t.Fatalf("expected LLEN 0 on missing key, got %d", res.Int)
	}
	if res := execOK(t, eng, "LPUSH", "mylist", "a", "b"); res.Int != 2 {
		t.Fatalf("expected LPUSH 2, got %d", res.Int)
	}
	if res := execOK(t, eng, "RPUSH", "mylist", "c"); res.Int != 3 {
		t.Fatalf("expected RPUSH 3, got %d", res.Int)
	}
	// List is [b, a, c]
	if res := execOK(t, eng, "LRANGE", "mylist", "0", "-1"); len(res.Array) != 3 ||
		string(res.Array[0].Bytes) != "b" || string(res.Array[2].Bytes) != "c" {
		t.Fatalf("unexpected LRANGE: %+v", res.Array)
	}
	if res := execOK(t, eng, "LINDEX", "mylist", "-2"); string(res.Bytes) != "a" {
		t.Fatalf("unexpected LINDEX(-2): %+v", res)
	}
	execOK(t, eng, "LSET", "mylist", "1", "a2")
	if res := execOK(t, eng, "LINDEX", "mylist", "1"); string(res.Bytes) != "a2" {
		t.Fatalf("unexpected LINDEX after LSET: %+v", res)
	}
	_, err := eng.Execute("LSET", [][]byte{b("missing"), b("0"), b("x")})
	assertCommandError(t, err, CodeNoSuchKey, ErrNoSuchKey)
	_, err = eng.Execute("LSET", [][]byte{b("mylist"), b("99"), b("x")})
	assertCommandError(t, err, CodeOutOfRange, ErrOutOfRange)

	if res := execOK(t, eng, "LPOP", "mylist"); string(res.Bytes) != "b" {
		t.Fatalf("unexpected LPOP: %+v", res)
	}
	if res := execOK(t, eng, "RPOP", "mylist", "2"); len(res.Array) != 2 ||
		string(res.Array[0].Bytes) != "c" || string(res.Array[1].Bytes) != "a2" {
		t.Fatalf("unexpected RPOP count: %+v", res.Array)
	}
	// Empty collection must be removed.
	if res := execOK(t, eng, "EXISTS", "mylist"); res.Int != 0 {
		t.Fatalf("expected empty list key deleted, EXISTS=%d", res.Int)
	}
	if res := execOK(t, eng, "TYPE", "mylist"); res.Str != "none" {
		t.Fatalf("expected type none after empty list removal, got %q", res.Str)
	}
}

func TestHashCommands(t *testing.T) {
	eng := newTestEngine()

	if res := execOK(t, eng, "HSET", "h", "f1", "v1", "f2", "10"); res.Int != 2 {
		t.Fatalf("expected HSET added 2, got %d", res.Int)
	}
	if res := execOK(t, eng, "HSET", "h", "f1", "v1-new"); res.Int != 0 {
		t.Fatalf("expected overwrite HSET added 0, got %d", res.Int)
	}
	if res := execOK(t, eng, "HGET", "h", "f1"); string(res.Bytes) != "v1-new" {
		t.Fatalf("unexpected HGET: %+v", res)
	}
	if res := execOK(t, eng, "HEXISTS", "h", "f1"); res.Int != 1 {
		t.Fatalf("expected HEXISTS 1, got %d", res.Int)
	}
	if res := execOK(t, eng, "HLEN", "h"); res.Int != 2 {
		t.Fatalf("expected HLEN 2, got %d", res.Int)
	}
	if res := execOK(t, eng, "HGETALL", "h"); len(res.Array) != 4 {
		t.Fatalf("expected HGETALL len 4, got %d", len(res.Array))
	}
	if keys := resultStringsSorted(execOK(t, eng, "HKEYS", "h")); len(keys) != 2 || keys[0] != "f1" || keys[1] != "f2" {
		t.Fatalf("unexpected HKEYS: %v", keys)
	}
	if vals := resultStringsSorted(execOK(t, eng, "HVALS", "h")); len(vals) != 2 || vals[0] != "10" || vals[1] != "v1-new" {
		t.Fatalf("unexpected HVALS: %v", vals)
	}
	if res := execOK(t, eng, "HINCRBY", "h", "f2", "-3"); res.Int != 7 {
		t.Fatalf("expected HINCRBY 7, got %d", res.Int)
	}
	execOK(t, eng, "HSET", "h", "max", strconv.FormatInt(math.MaxInt64, 10))
	_, err := eng.Execute("HINCRBY", [][]byte{b("h"), b("max"), b("1")})
	assertCommandError(t, err, CodeIntegerOverflow, ErrIntegerOverflow)

	if res := execOK(t, eng, "HDEL", "h", "f1", "f2", "max"); res.Int != 3 {
		t.Fatalf("expected HDEL 3, got %d", res.Int)
	}
	if res := execOK(t, eng, "EXISTS", "h"); res.Int != 0 {
		t.Fatalf("expected empty hash key removed, EXISTS=%d", res.Int)
	}
}

func TestSetCommands(t *testing.T) {
	eng := newTestEngine()

	if res := execOK(t, eng, "SADD", "s1", "a", "b", "c", "a"); res.Int != 3 {
		t.Fatalf("expected SADD 3, got %d", res.Int)
	}
	execOK(t, eng, "SADD", "s2", "b", "c", "d")

	if res := execOK(t, eng, "SCARD", "s1"); res.Int != 3 {
		t.Fatalf("expected SCARD 3, got %d", res.Int)
	}
	if res := execOK(t, eng, "SISMEMBER", "s1", "b"); res.Int != 1 {
		t.Fatalf("expected SISMEMBER 1, got %d", res.Int)
	}
	if got := resultStringsSorted(execOK(t, eng, "SUNION", "s1", "s2", "missing")); len(got) != 4 || got[0] != "a" || got[3] != "d" {
		t.Fatalf("unexpected SUNION: %v", got)
	}
	if got := resultStringsSorted(execOK(t, eng, "SINTER", "s1", "s2")); len(got) != 2 || got[0] != "b" || got[1] != "c" {
		t.Fatalf("unexpected SINTER: %v", got)
	}
	if got := resultStringsSorted(execOK(t, eng, "SINTER", "s1", "missing")); len(got) != 0 {
		t.Fatalf("expected empty SINTER with missing key, got %v", got)
	}
	if got := resultStringsSorted(execOK(t, eng, "SDIFF", "s1", "s2")); len(got) != 1 || got[0] != "a" {
		t.Fatalf("unexpected SDIFF: %v", got)
	}

	if res := execOK(t, eng, "SREM", "s1", "a", "b", "c"); res.Int != 3 {
		t.Fatalf("expected SREM 3, got %d", res.Int)
	}
	if res := execOK(t, eng, "EXISTS", "s1"); res.Int != 0 {
		t.Fatalf("expected empty set key removed")
	}
}

func TestZSetCommands(t *testing.T) {
	eng := newTestEngine()

	// Invalid score midway must fail with no partial writes.
	_, err := eng.Execute("ZADD", [][]byte{b("z"), b("1"), b("a"), b("NaN"), b("b")})
	assertCommandError(t, err, CodeNotFloat, ErrNotFloat)
	if res := execOK(t, eng, "ZCARD", "z"); res.Int != 0 {
		t.Fatalf("expected no partial write on invalid ZADD score, ZCARD=%d", res.Int)
	}

	if res := execOK(t, eng, "ZADD", "z", "2.5", "b", "1", "a", "2.5", "c"); res.Int != 3 {
		t.Fatalf("expected ZADD 3, got %d", res.Int)
	}
	if res := execOK(t, eng, "ZSCORE", "z", "b"); string(res.Bytes) != "2.5" {
		t.Fatalf("unexpected ZSCORE: %+v", res)
	}
	if res := execOK(t, eng, "ZRANK", "z", "c"); res.Int != 2 {
		t.Fatalf("expected ZRANK(c)=2, got %d", res.Int)
	}
	if res := execOK(t, eng, "ZREVRANK", "z", "a"); res.Int != 2 {
		t.Fatalf("expected ZREVRANK(a)=2, got %d", res.Int)
	}
	if res := execOK(t, eng, "ZRANGE", "z", "0", "-1", "WITHSCORES"); len(res.Array) != 6 ||
		string(res.Array[0].Bytes) != "a" || string(res.Array[1].Bytes) != "1" {
		t.Fatalf("unexpected ZRANGE WITHSCORES: %+v", res.Array)
	}
	if res := execOK(t, eng, "ZREVRANGE", "z", "0", "0"); len(res.Array) != 1 || string(res.Array[0].Bytes) != "c" {
		t.Fatalf("unexpected ZREVRANGE: %+v", res.Array)
	}
	if res := execOK(t, eng, "ZINCRBY", "z", "10", "a"); string(res.Bytes) != "11" {
		t.Fatalf("unexpected ZINCRBY: %+v", res)
	}
	if res := execOK(t, eng, "ZRANK", "z", "a"); res.Int != 2 {
		t.Fatalf("expected a rank 2 after ZINCRBY, got %d", res.Int)
	}
	if res := execOK(t, eng, "ZREM", "z", "a", "b", "c"); res.Int != 3 {
		t.Fatalf("expected ZREM 3, got %d", res.Int)
	}
	if res := execOK(t, eng, "EXISTS", "z"); res.Int != 0 {
		t.Fatalf("expected empty zset key removed")
	}
}

func TestCrossTypeWrongTypeInteractions(t *testing.T) {
	eng := newTestEngine()
	execOK(t, eng, "SET", "str", "val")
	execOK(t, eng, "RPUSH", "lst", "x")
	execOK(t, eng, "HSET", "hsh", "f", "v")
	execOK(t, eng, "SADD", "set", "m")
	execOK(t, eng, "ZADD", "zst", "1", "m")

	if res := execOK(t, eng, "TYPE", "lst"); res.Str != "list" {
		t.Fatalf("expected type list, got %q", res.Str)
	}
	if res := execOK(t, eng, "TYPE", "hsh"); res.Str != "hash" {
		t.Fatalf("expected type hash, got %q", res.Str)
	}
	if res := execOK(t, eng, "TYPE", "set"); res.Str != "set" {
		t.Fatalf("expected type set, got %q", res.Str)
	}
	if res := execOK(t, eng, "TYPE", "zst"); res.Str != "zset" {
		t.Fatalf("expected type zset, got %q", res.Str)
	}

	checks := []struct {
		cmd  string
		args [][]byte
	}{
		{"GET", [][]byte{b("lst")}},
		{"INCR", [][]byte{b("hsh")}},
		{"LPUSH", [][]byte{b("str"), b("x")}},
		{"HGET", [][]byte{b("set"), b("f")}},
		{"SADD", [][]byte{b("zst"), b("m")}},
		{"SUNION", [][]byte{b("set"), b("str")}},
		{"ZADD", [][]byte{b("lst"), b("1"), b("m")}},
	}
	for _, tc := range checks {
		_, err := eng.Execute(tc.cmd, tc.args)
		assertCommandError(t, err, CodeWrongType, ErrWrongType)
	}

	// MGET returns null for non-string keys, matching Redis.
	res := execOK(t, eng, "MGET", "str", "lst", "hsh", "set", "zst")
	if string(res.Array[0].Bytes) != "val" || res.Array[1].Kind != KindNull || res.Array[4].Kind != KindNull {
		t.Fatalf("unexpected cross-type MGET: %+v", res.Array)
	}
	if res := execOK(t, eng, "DBSIZE"); res.Int != 5 {
		t.Fatalf("expected DBSIZE 5, got %d", res.Int)
	}
	execOK(t, eng, "FLUSHDB")
	if res := execOK(t, eng, "DBSIZE"); res.Int != 0 {
		t.Fatalf("expected DBSIZE 0 after FLUSHDB, got %d", res.Int)
	}
}

func TestConcurrentCollections(t *testing.T) {
	eng := newTestEngine()
	const workers = 16
	const iters = 50
	var wg sync.WaitGroup
	wg.Add(workers)
	for w := 0; w < workers; w++ {
		go func(id int) {
			defer wg.Done()
			for i := 0; i < iters; i++ {
				_, _ = eng.Execute("RPUSH", [][]byte{b("cl"), b(strconv.Itoa(i))})
				_, _ = eng.Execute("HINCRBY", [][]byte{b("ch"), b("cnt"), b("1")})
				_, _ = eng.Execute("SADD", [][]byte{b("cs"), b(strconv.Itoa(id*iters + i))})
				_, _ = eng.Execute("ZINCRBY", [][]byte{b("cz"), b("1"), b("score")})
			}
		}(w)
	}
	wg.Wait()

	want := int64(workers * iters)
	if res := execOK(t, eng, "LLEN", "cl"); res.Int != want {
		t.Fatalf("concurrent LLEN=%d, want %d", res.Int, want)
	}
	if res := execOK(t, eng, "HGET", "ch", "cnt"); !bytes.Equal(res.Bytes, []byte(strconv.FormatInt(want, 10))) {
		t.Fatalf("concurrent HINCRBY=%q, want %d", res.Bytes, want)
	}
	if res := execOK(t, eng, "SCARD", "cs"); res.Int != want {
		t.Fatalf("concurrent SCARD=%d, want %d", res.Int, want)
	}
	if res := execOK(t, eng, "ZSCORE", "cz", "score"); string(res.Bytes) != strconv.FormatInt(want, 10) {
		t.Fatalf("concurrent ZINCRBY=%q, want %d", res.Bytes, want)
	}
}

func BenchmarkEngineLPush(b *testing.B) {
	eng := newTestEngine()
	args := [][]byte{[]byte("l"), []byte("v")}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = eng.Execute("LPUSH", args)
	}
}

func BenchmarkEngineHSet(b *testing.B) {
	eng := newTestEngine()
	args := [][]byte{[]byte("h"), []byte("f"), []byte("v")}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = eng.Execute("HSET", args)
	}
}

func BenchmarkEngineSAdd(b *testing.B) {
	eng := newTestEngine()
	args := [][]byte{[]byte("s"), []byte("m")}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = eng.Execute("SADD", args)
	}
}

func BenchmarkEngineZAdd(b *testing.B) {
	eng := newTestEngine()
	args := [][]byte{[]byte("z"), []byte("1.5"), []byte("m")}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = eng.Execute("ZADD", args)
	}
}
