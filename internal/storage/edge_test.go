package storage

import (
	"errors"
	"testing"
	"time"

	"cachex/internal/eviction"
)

func TestStoreEdgeCasesAndNilReceivers(t *testing.T) {
	// Nil collection receivers must behave safely.
	var nilList *List
	var nilHash *Hash
	var nilSet *Set
	var nilZSet *ZSet

	if nilList.Len() != 0 || nilList.MemBytes() != 0 || nilList.Clone() != nil || len(nilList.Range(0, -1)) != 0 {
		t.Fatal("nil List methods returned unexpected values")
	}
	if nilHash.Len() != 0 || nilHash.MemBytes() != 0 || nilHash.Clone() != nil || nilHash.Delete("x") || nilHash.Exists("x") || len(nilHash.Keys()) != 0 || len(nilHash.Values()) != 0 || len(nilHash.GetAll()) != 0 {
		t.Fatal("nil Hash methods returned unexpected values")
	}
	if _, ok := nilHash.Get("x"); ok {
		t.Fatal("nil Hash.Get should return false")
	}
	if nilSet.Len() != 0 || nilSet.MemBytes() != 0 || nilSet.Clone() != nil || nilSet.Remove("x") || nilSet.Contains("x") || len(nilSet.Members()) != 0 {
		t.Fatal("nil Set methods returned unexpected values")
	}
	if nilZSet.Card() != 0 || nilZSet.MemBytes() != 0 || nilZSet.Clone() != nil || nilZSet.Remove("x") || len(nilZSet.Range(0, -1)) != 0 || len(nilZSet.RevRange(0, -1)) != 0 {
		t.Fatal("nil ZSet methods returned unexpected values")
	}
	if _, ok := nilZSet.Score("x"); ok {
		t.Fatal("nil ZSet.Score should return false")
	}
	if _, ok := nilZSet.Rank("x"); ok {
		t.Fatal("nil ZSet.Rank should return false")
	}
	if _, ok := nilZSet.RevRank("x"); ok {
		t.Fatal("nil ZSet.RevRank should return false")
	}

	// Empty-range and negative-index edge cases.
	l := NewList()
	if _, ok := l.PopFront(); ok {
		t.Fatal("empty PopFront should return false")
	}
	if _, ok := l.PopBack(); ok {
		t.Fatal("empty PopBack should return false")
	}
	l.PushBack([]byte("only"))
	if got := l.Range(5, 10); len(got) != 0 {
		t.Fatalf("expected empty out-of-range slice, got %v", got)
	}
	if got := l.Range(-10, 10); len(got) != 1 {
		t.Fatalf("expected clamped full range, got %v", got)
	}
	if _, ok := l.Index(10); ok {
		t.Fatal("expected out-of-range Index false")
	}
	if _, ok := l.Index(-10); ok {
		t.Fatal("expected negative out-of-range Index false")
	}
	// Empty clampRange.
	if _, _, ok := clampRange(0, 0, 0); ok {
		t.Fatal("expected clampRange on empty length to return false")
	}

	// Check Set/Delete/Exists/GetMany/TTL/Persist/SetExpire on expired & missing keys.
	clk := newFakeClock()
	s := NewMemoryStoreWithOptions(StoreOptions{
		Clock:          clk.Now,
		MaxMemoryBytes: 500,
		Policy:         eviction.PolicyNoEviction,
	})
	if s.Delete() != 0 || s.Exists() != 0 {
		t.Fatal("expected empty Delete/Exists to return 0")
	}
	if s.SetExpire("missing", clk.Now().Add(time.Second)) {
		t.Fatal("SetExpire on missing key should return false")
	}
	if s.Persist("missing") {
		t.Fatal("Persist on missing key should return false")
	}
	if _, _, exists := s.TTL("missing"); exists {
		t.Fatal("TTL on missing key should return exists=false")
	}
	if s.PurgeExpired(0) != 0 {
		t.Fatal("PurgeExpired(0) should return 0")
	}
	if err := s.CheckMemory("k", 0); err != nil {
		t.Fatalf("CheckMemory(0) should be nil, got %v", err)
	}

	// SetWithOptions with already-expired timestamp deletes existing key immediately.
	s.Set("k", StringEntry([]byte("v")))
	applied, err := s.SetWithOptions("k", StringEntry([]byte("v2")), SetOptions{
		HasExpiry: true,
		ExpiresAt: clk.Now().Add(-time.Second),
	})
	if err != nil || !applied {
		t.Fatalf("expected immediate-expiry SetWithOptions ok, got applied=%v err=%v", applied, err)
	}
	if _, ok := s.Get("k"); ok {
		t.Fatal("key set with past expiry must be deleted immediately")
	}

	// Lazy expiration through ReadKey, ReadKeys, GetMany, Exists, Type, Delete, TTL, Persist.
	s.Set("exp", StringEntry([]byte("v")))
	s.SetExpire("exp", clk.Now().Add(time.Second))
	clk.Advance(2 * time.Second)
	s.ReadKey("exp", func(_ Entry, exists bool) {
		if exists {
			t.Fatal("ReadKey exposed expired key")
		}
	})

	s.Set("exp2", StringEntry([]byte("v")))
	s.SetExpire("exp2", clk.Now().Add(time.Second))
	clk.Advance(2 * time.Second)
	s.ReadKeys([]string{"exp2"}, func(res []GetResult) {
		if res[0].Found {
			t.Fatal("ReadKeys exposed expired key")
		}
	})

	s.Set("exp3", StringEntry([]byte("v")))
	s.SetExpire("exp3", clk.Now().Add(time.Second))
	clk.Advance(2 * time.Second)
	if res := s.GetMany([]string{"exp3"}); res[0].Found {
		t.Fatal("GetMany exposed expired key")
	}

	s.Set("exp4", StringEntry([]byte("v")))
	s.SetExpire("exp4", clk.Now().Add(time.Second))
	clk.Advance(2 * time.Second)
	if s.Exists("exp4") != 0 {
		t.Fatal("Exists counted expired key")
	}

	s.Set("exp5", StringEntry([]byte("v")))
	s.SetExpire("exp5", clk.Now().Add(time.Second))
	clk.Advance(2 * time.Second)
	if s.Type("exp5") != TypeNone {
		t.Fatal("Type exposed expired key")
	}

	s.Set("exp6", StringEntry([]byte("v")))
	s.SetExpire("exp6", clk.Now().Add(time.Second))
	clk.Advance(2 * time.Second)
	if s.Delete("exp6") != 0 {
		t.Fatal("Delete counted expired key")
	}

	s.Set("exp7", StringEntry([]byte("v")))
	s.SetExpire("exp7", clk.Now().Add(time.Second))
	clk.Advance(2 * time.Second)
	if _, _, exists := s.TTL("exp7"); exists {
		t.Fatal("TTL exposed expired key")
	}

	s.Set("exp8", StringEntry([]byte("v")))
	s.SetExpire("exp8", clk.Now().Add(time.Second))
	clk.Advance(2 * time.Second)
	if s.Persist("exp8") {
		t.Fatal("Persist returned true on expired key")
	}

	// SetExpire with past timestamp removes key immediately.
	s.Set("past", StringEntry([]byte("v")))
	if !s.SetExpire("past", clk.Now().Add(-time.Second)) {
		t.Fatal("SetExpire past on live key should return true")
	}
	if _, ok := s.Get("past"); ok {
		t.Fatal("SetExpire past did not delete key")
	}

	// ReplayMutation edge cases: Flush, Delete, Set expired, duplicate seq, unknown op.
	s.AdvanceSeq(10)
	if s.ApplyReplayMutation(Mutation{Seq: 5, Op: MutationSet, Key: "old", Entry: StringEntry([]byte("x"))}) {
		t.Fatal("replay applied stale sequence")
	}
	s.ApplyReplayMutation(Mutation{Seq: 11, Op: MutationSet, Key: "replayed", Entry: StringEntry([]byte("ok"))})
	s.ApplyReplayMutation(Mutation{Seq: 12, Op: MutationDelete, Key: "replayed"})
	s.ApplyReplayMutation(Mutation{Seq: 13, Op: MutationFlush})
	if s.ApplyReplayMutation(Mutation{Seq: 14, Op: MutationOp(99)}) {
		t.Fatal("replay applied unknown op")
	}

	// CheckMemory rejecting oversized delta on noeviction.
	if err := s.CheckMemory("k", 10000); !errors.Is(err, eviction.ErrOOM) {
		t.Fatalf("expected ErrOOM from CheckMemory, got %v", err)
	}
}
