package engine

import (
	"testing"
	"time"

	"cachex/internal/eviction"
	"cachex/internal/storage"
)

type testClock struct {
	now time.Time
}

func (c *testClock) Now() time.Time { return c.now }

func TestExpirationCommandsAndSetOptions(t *testing.T) {
	clk := &testClock{now: time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)}
	store := storage.NewMemoryStoreWithOptions(storage.StoreOptions{
		Clock: clk.Now,
	})
	eng := NewEngine(store)

	// SET with EX, NX, XX, KEEPTTL.
	execOK(t, eng, "SET", "k", "v1", "EX", "10")
	if res := execOK(t, eng, "TTL", "k"); res.Int != 10 {
		t.Fatalf("expected TTL 10, got %d", res.Int)
	}
	if res := execOK(t, eng, "PTTL", "k"); res.Int != 10000 {
		t.Fatalf("expected PTTL 10000, got %d", res.Int)
	}

	// NX fails when key exists.
	if res := execOK(t, eng, "SET", "k", "v2", "NX"); res.Kind != KindNull {
		t.Fatalf("expected SET NX on existing key to return null, got %+v", res)
	}
	// XX + KEEPTTL preserves TTL.
	clk.now = clk.now.Add(3 * time.Second)
	execOK(t, eng, "SET", "k", "v3", "XX", "KEEPTTL")
	if res := execOK(t, eng, "GET", "k"); string(res.Bytes) != "v3" {
		t.Fatalf("unexpected GET after SET XX KEEPTTL: %+v", res)
	}
	if res := execOK(t, eng, "TTL", "k"); res.Int != 7 {
		t.Fatalf("expected preserved TTL 7, got %d", res.Int)
	}

	// Plain SET clears TTL.
	execOK(t, eng, "SET", "k", "v4")
	if res := execOK(t, eng, "TTL", "k"); res.Int != -1 {
		t.Fatalf("expected TTL -1 after plain SET, got %d", res.Int)
	}

	// EXPIRE / PERSIST / EXPIREAT / PEXPIREAT.
	if res := execOK(t, eng, "EXPIRE", "k", "20"); res.Int != 1 {
		t.Fatalf("expected EXPIRE 1, got %d", res.Int)
	}
	if res := execOK(t, eng, "PERSIST", "k"); res.Int != 1 {
		t.Fatalf("expected PERSIST 1, got %d", res.Int)
	}
	if res := execOK(t, eng, "PERSIST", "k"); res.Int != 0 {
		t.Fatalf("expected second PERSIST 0, got %d", res.Int)
	}

	future := clk.now.Add(5 * time.Second)
	execOK(t, eng, "PEXPIREAT", "k", itoa(future.UnixMilli()))
	if res := execOK(t, eng, "PTTL", "k"); res.Int != 5000 {
		t.Fatalf("expected PTTL 5000, got %d", res.Int)
	}

	clk.now = clk.now.Add(6 * time.Second)
	if res := execOK(t, eng, "GET", "k"); res.Kind != KindNull {
		t.Fatalf("expected expired GET null, got %+v", res)
	}
	if res := execOK(t, eng, "TTL", "k"); res.Int != -2 {
		t.Fatalf("expected TTL -2 for expired/missing key, got %d", res.Int)
	}

	// Invalid SET option combinations.
	for _, bad := range [][][]byte{
		{b("a"), b("b"), b("BOGUS")},
		{b("a"), b("b"), b("EX"), b("0")},
		{b("a"), b("b"), b("EX"), b("5"), b("PX"), b("100")},
		{b("a"), b("b"), b("NX"), b("XX")},
	} {
		_, err := eng.Execute("SET", bad)
		assertCommandError(t, err, CodeInvalidArgument, ErrInvalidArgument)
	}
}

func TestSetOOMError(t *testing.T) {
	store := storage.NewMemoryStoreWithOptions(storage.StoreOptions{
		MaxMemoryBytes: 50,
		Policy:         eviction.PolicyNoEviction,
	})
	eng := NewEngine(store)
	_, err := eng.Execute("SET", [][]byte{b("big"), b("1234567890")})
	assertCommandError(t, err, CodeOOM, ErrOOM)
}

func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	neg := n < 0
	if neg {
		n = -n
	}
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
