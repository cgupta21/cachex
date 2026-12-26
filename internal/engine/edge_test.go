package engine

import (
	"errors"
	"strings"
	"testing"

	"cachex/internal/storage"
)

type stubPersistCtrl struct {
	saveErr   error
	bgSaveErr error
	lastSave  int64
}

func (s *stubPersistCtrl) Save() error     { return s.saveErr }
func (s *stubPersistCtrl) BGSave() error   { return s.bgSaveErr }
func (s *stubPersistCtrl) LastSave() int64 { return s.lastSave }

func TestEngineEdgeCasesAndErrorPaths(t *testing.T) {
	eng := newTestEngine()
	if eng.Store() == nil {
		t.Fatal("expected non-nil Store")
	}

	// ResultKind.String and CommandError.Error formatting.
	for _, k := range []ResultKind{KindNull, KindSimpleString, KindBulkString, KindInteger, KindArray, ResultKind(99)} {
		if k.String() == "" {
			t.Fatalf("empty ResultKind.String() for %d", k)
		}
	}
	ce := &CommandError{Code: CodeWrongArity, Command: "SET", Message: "bad", Cause: ErrWrongArity}
	if !strings.Contains(ce.Error(), "SET") {
		t.Fatalf("unexpected CommandError.Error(): %q", ce.Error())
	}
	ce2 := &CommandError{Code: CodeEmptyCommand, Message: "empty", Cause: ErrEmptyCommand}
	if !strings.Contains(ce2.Error(), "empty") {
		t.Fatalf("unexpected CommandError.Error(): %q", ce2.Error())
	}

	// Registry validation errors.
	reg := NewRegistry()
	if err := reg.Register(Command{Name: "", Handler: handlePing}); err == nil {
		t.Fatal("expected empty name register error")
	}
	if err := reg.Register(Command{Name: "X", Handler: nil}); err == nil {
		t.Fatal("expected nil handler register error")
	}
	if err := reg.Register(Command{Name: "X", MinArgs: -1, Handler: handlePing}); err == nil {
		t.Fatal("expected negative MinArgs register error")
	}
	if err := reg.Register(Command{Name: "X", MinArgs: 3, MaxArgs: 1, Handler: handlePing}); err == nil {
		t.Fatal("expected MaxArgs < MinArgs register error")
	}

	// Persistence commands with nil controller and stub controller.
	nilReg := NewRegistry()
	if err := RegisterPersistenceCommands(nilReg, nil); err != nil {
		t.Fatalf("RegisterPersistenceCommands(nil): %v", err)
	}
	nilEng := NewEngineWithRegistry(storage.NewMemoryStore(), nilReg)
	if _, err := nilEng.Execute("SAVE", nil); err == nil {
		t.Fatal("expected SAVE error when controller nil")
	}
	if _, err := nilEng.Execute("BGSAVE", nil); err == nil {
		t.Fatal("expected BGSAVE error when controller nil")
	}
	if res := execOK(t, nilEng, "LASTSAVE"); res.Int != 0 {
		t.Fatalf("expected LASTSAVE 0 when controller nil, got %d", res.Int)
	}

	ctrl := &stubPersistCtrl{lastSave: 12345}
	okReg := NewRegistry()
	_ = RegisterPersistenceCommands(okReg, ctrl)
	okEng := NewEngineWithRegistry(storage.NewMemoryStore(), okReg)
	if res := execOK(t, okEng, "SAVE"); res.Str != "OK" {
		t.Fatalf("unexpected SAVE: %+v", res)
	}
	if res := execOK(t, okEng, "BGSAVE"); res.Str != "Background saving started" {
		t.Fatalf("unexpected BGSAVE: %+v", res)
	}
	if res := execOK(t, okEng, "LASTSAVE"); res.Int != 12345 {
		t.Fatalf("unexpected LASTSAVE: %d", res.Int)
	}
	ctrl.saveErr = errors.New("disk full")
	ctrl.bgSaveErr = errors.New("busy")
	if _, err := okEng.Execute("SAVE", nil); err == nil {
		t.Fatal("expected SAVE error propagation")
	}
	if _, err := okEng.Execute("BGSAVE", nil); err == nil {
		t.Fatal("expected BGSAVE error propagation")
	}

	// Expiration command edge cases.
	execOK(t, eng, "SET", "k", "v")
	if res := execOK(t, eng, "PEXPIRE", "k", "5000"); res.Int != 1 {
		t.Fatalf("expected PEXPIRE 1, got %d", res.Int)
	}
	if res := execOK(t, eng, "EXPIREAT", "k", "4102444800"); res.Int != 1 {
		t.Fatalf("expected EXPIREAT 1, got %d", res.Int)
	}
	if res := execOK(t, eng, "EXPIRE", "missing", "10"); res.Int != 0 {
		t.Fatalf("expected EXPIRE missing 0, got %d", res.Int)
	}
	if res := execOK(t, eng, "PEXPIRE", "missing", "10"); res.Int != 0 {
		t.Fatalf("expected PEXPIRE missing 0, got %d", res.Int)
	}
	if res := execOK(t, eng, "EXPIREAT", "missing", "4102444800"); res.Int != 0 {
		t.Fatalf("expected EXPIREAT missing 0, got %d", res.Int)
	}
	if res := execOK(t, eng, "PEXPIREAT", "missing", "4102444800000"); res.Int != 0 {
		t.Fatalf("expected PEXPIREAT missing 0, got %d", res.Int)
	}
	if res := execOK(t, eng, "PTTL", "missing"); res.Int != -2 {
		t.Fatalf("expected PTTL missing -2, got %d", res.Int)
	}
	for _, cmd := range []string{"EXPIRE", "PEXPIRE", "EXPIREAT", "PEXPIREAT"} {
		_, err := eng.Execute(cmd, [][]byte{b("k"), b("abc")})
		assertCommandError(t, err, CodeNotInteger, ErrNotInteger)
	}

	// Missing-key & wrong-type coverage across list/hash/set/zset commands.
	execOK(t, eng, "SADD", "myset", "a", "b")
	if members := resultStringsSorted(execOK(t, eng, "SMEMBERS", "myset")); len(members) != 2 {
		t.Fatalf("unexpected SMEMBERS: %v", members)
	}
	if res := execOK(t, eng, "SMEMBERS", "missing"); len(res.Array) != 0 {
		t.Fatalf("expected empty SMEMBERS on missing key, got %v", res.Array)
	}
	if res := execOK(t, eng, "HGETALL", "missing"); len(res.Array) != 0 {
		t.Fatal("expected empty HGETALL")
	}
	if res := execOK(t, eng, "HKEYS", "missing"); len(res.Array) != 0 {
		t.Fatal("expected empty HKEYS")
	}
	if res := execOK(t, eng, "HVALS", "missing"); len(res.Array) != 0 {
		t.Fatal("expected empty HVALS")
	}
	if res := execOK(t, eng, "HEXISTS", "missing", "f"); res.Int != 0 {
		t.Fatal("expected HEXISTS missing 0")
	}
	if res := execOK(t, eng, "HLEN", "missing"); res.Int != 0 {
		t.Fatal("expected HLEN missing 0")
	}
	if res := execOK(t, eng, "HDEL", "missing", "f"); res.Int != 0 {
		t.Fatal("expected HDEL missing 0")
	}
	if res := execOK(t, eng, "LRANGE", "missing", "0", "-1"); len(res.Array) != 0 {
		t.Fatal("expected empty LRANGE missing")
	}
	if res := execOK(t, eng, "LINDEX", "missing", "0"); res.Kind != KindNull {
		t.Fatal("expected null LINDEX missing")
	}
	if res := execOK(t, eng, "LPOP", "missing"); res.Kind != KindNull {
		t.Fatal("expected null LPOP missing")
	}
	if res := execOK(t, eng, "SREM", "missing", "m"); res.Int != 0 {
		t.Fatal("expected SREM missing 0")
	}
	if res := execOK(t, eng, "SISMEMBER", "missing", "m"); res.Int != 0 {
		t.Fatal("expected SISMEMBER missing 0")
	}
	if res := execOK(t, eng, "SCARD", "missing"); res.Int != 0 {
		t.Fatal("expected SCARD missing 0")
	}
	if res := execOK(t, eng, "ZREM", "missing", "m"); res.Int != 0 {
		t.Fatal("expected ZREM missing 0")
	}
	if res := execOK(t, eng, "ZSCORE", "missing", "m"); res.Kind != KindNull {
		t.Fatal("expected null ZSCORE missing")
	}
	if res := execOK(t, eng, "ZCARD", "missing"); res.Int != 0 {
		t.Fatal("expected ZCARD missing 0")
	}
	if res := execOK(t, eng, "ZRANK", "missing", "m"); res.Kind != KindNull {
		t.Fatal("expected null ZRANK missing")
	}
	if res := execOK(t, eng, "ZRANGE", "missing", "0", "-1"); len(res.Array) != 0 {
		t.Fatal("expected empty ZRANGE missing")
	}
	if res := execOK(t, eng, "SDIFF", "missing", "myset"); len(res.Array) != 0 {
		t.Fatal("expected empty SDIFF missing")
	}

	// Wrong-type errors on remaining collection commands.
	for _, tc := range []struct {
		cmd  string
		args [][]byte
	}{
		{"HEXISTS", [][]byte{b("k"), b("f")}},
		{"HGETALL", [][]byte{b("k")}},
		{"HLEN", [][]byte{b("k")}},
		{"HKEYS", [][]byte{b("k")}},
		{"HVALS", [][]byte{b("k")}},
		{"HDEL", [][]byte{b("k"), b("f")}},
		{"LLEN", [][]byte{b("k")}},
		{"LRANGE", [][]byte{b("k"), b("0"), b("-1")}},
		{"LINDEX", [][]byte{b("k"), b("0")}},
		{"LPOP", [][]byte{b("k")}},
		{"SMEMBERS", [][]byte{b("k")}},
		{"SISMEMBER", [][]byte{b("k"), b("m")}},
		{"SCARD", [][]byte{b("k")}},
		{"SREM", [][]byte{b("k"), b("m")}},
		{"SINTER", [][]byte{b("myset"), b("k")}},
		{"SDIFF", [][]byte{b("myset"), b("k")}},
		{"ZSCORE", [][]byte{b("k"), b("m")}},
		{"ZCARD", [][]byte{b("k")}},
		{"ZRANK", [][]byte{b("k"), b("m")}},
		{"ZRANGE", [][]byte{b("k"), b("0"), b("-1")}},
		{"ZREM", [][]byte{b("k"), b("m")}},
		{"ZINCRBY", [][]byte{b("k"), b("1"), b("m")}},
	} {
		_, err := eng.Execute(tc.cmd, tc.args)
		assertCommandError(t, err, CodeWrongType, ErrWrongType)
	}

	// SET PX + invalid SET/HSET/ZADD/LPOP/LRANGE/ZRANGE syntax edge cases.
	execOK(t, eng, "SET", "pxk", "v", "PX", "5000")
	_, err := eng.Execute("SET", [][]byte{b("a"), b("b"), b("PX"), b("0")})
	assertCommandError(t, err, CodeInvalidArgument, ErrInvalidArgument)
	_, err = eng.Execute("SET", [][]byte{b("a"), b("b"), b("EX")})
	assertCommandError(t, err, CodeInvalidArgument, ErrInvalidArgument)
	_, err = eng.Execute("SET", [][]byte{b("a"), b("b"), b("PX")})
	assertCommandError(t, err, CodeInvalidArgument, ErrInvalidArgument)
	_, err = eng.Execute("HSET", [][]byte{b("h"), b("f")})
	assertCommandError(t, err, CodeWrongArity, ErrWrongArity)
	_, err = eng.Execute("ZADD", [][]byte{b("z"), b("1")})
	assertCommandError(t, err, CodeWrongArity, ErrWrongArity)
	_, err = eng.Execute("ZRANGE", [][]byte{b("z"), b("0"), b("-1"), b("BADOPT")})
	assertCommandError(t, err, CodeInvalidArgument, ErrInvalidArgument)
	_, err = eng.Execute("LPOP", [][]byte{b("l"), b("-1")})
	assertCommandError(t, err, CodeNotInteger, ErrNotInteger)
}
