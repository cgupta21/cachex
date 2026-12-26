package storage

import (
	"bytes"
	"errors"
	"math"
	"testing"
)

func TestListOperationsAndIsolation(t *testing.T) {
	l := NewList()
	if l.Len() != 0 {
		t.Fatalf("expected empty list len 0, got %d", l.Len())
	}

	input := []byte("a\x00b")
	l.PushFront(input)
	input[0] = 'X'

	l.PushBack([]byte("c"))
	l.PushFront([]byte("z"))
	// Order: [z, a\x00b, c]
	if l.Len() != 3 {
		t.Fatalf("expected len 3, got %d", l.Len())
	}

	got, ok := l.Index(1)
	if !ok || !bytes.Equal(got, []byte("a\x00b")) {
		t.Fatalf("unexpected Index(1): ok=%v val=%q", ok, got)
	}
	got[0] = 'Q'
	recheck, _ := l.Index(-2)
	if !bytes.Equal(recheck, []byte("a\x00b")) {
		t.Fatalf("mutation leaked into list: %q", recheck)
	}

	if !l.Set(-1, []byte("end")) {
		t.Fatal("expected Set(-1) to succeed")
	}
	if l.Set(10, []byte("nope")) {
		t.Fatal("expected out-of-range Set to return false")
	}

	r := l.Range(0, -1)
	if len(r) != 3 || string(r[0]) != "z" || !bytes.Equal(r[1], []byte("a\x00b")) || string(r[2]) != "end" {
		t.Fatalf("unexpected Range: %q", r)
	}

	cp := l.Clone()
	front, ok := l.PopFront()
	if !ok || string(front) != "z" {
		t.Fatalf("unexpected PopFront: %v %q", ok, front)
	}
	back, ok := l.PopBack()
	if !ok || string(back) != "end" {
		t.Fatalf("unexpected PopBack: %v %q", ok, back)
	}
	if l.Len() != 1 || cp.Len() != 3 {
		t.Fatalf("clone was affected by mutation: orig=%d clone=%d", l.Len(), cp.Len())
	}
}

func TestHashAndSetOperationsAndIsolation(t *testing.T) {
	h := NewHash()
	v := []byte("v\x00\xff")
	if !h.Set("f1", v) {
		t.Fatal("expected first Set to report added=true")
	}
	v[0] = 'X'
	if h.Set("f1", []byte("updated")) {
		t.Fatal("expected overwrite Set to report added=false")
	}
	got, ok := h.Get("f1")
	if !ok || string(got) != "updated" {
		t.Fatalf("unexpected HGet: %v %q", ok, got)
	}
	got[0] = 'Z'
	got2, _ := h.Get("f1")
	if string(got2) != "updated" {
		t.Fatalf("hash mutation leaked: %q", got2)
	}
	if !h.Exists("f1") || h.Len() != 1 {
		t.Fatalf("unexpected hash state: exists=%v len=%d", h.Exists("f1"), h.Len())
	}
	hClone := h.Clone()
	if !h.Delete("f1") || h.Len() != 0 || hClone.Len() != 1 {
		t.Fatalf("hash delete/clone mismatch: len=%d clone=%d", h.Len(), hClone.Len())
	}

	s := NewSet()
	if !s.Add("m\x001") {
		t.Fatal("expected first Add to return true")
	}
	if s.Add("m\x001") {
		t.Fatal("expected duplicate Add to return false")
	}
	if !s.Contains("m\x001") || s.Len() != 1 {
		t.Fatalf("unexpected set state")
	}
	sClone := s.Clone()
	if !s.Remove("m\x001") || s.Len() != 0 || sClone.Len() != 1 {
		t.Fatalf("set remove/clone mismatch")
	}
}

func assertZSetInvariants(t *testing.T, z *ZSet) {
	t.Helper()
	if len(z.dict) != z.length {
		t.Fatalf("dict len (%d) != skip list length (%d)", len(z.dict), z.length)
	}

	// Build level-0 order and validate backward pointers + tail + dict consistency.
	positions := make(map[*skipNode]int, z.length)
	var prev *skipNode
	var cur = z.head.levels[0].forward
	idx := 0
	for cur != nil {
		if cur.backward != prev {
			t.Fatalf("broken backward pointer at index %d (%q)", idx, cur.member)
		}
		if prev != nil && !zsetLess(prev.score, prev.member, cur.score, cur.member) {
			t.Fatalf("order violation: (%v, %q) before (%v, %q)", prev.score, prev.member, cur.score, cur.member)
		}
		score, ok := z.dict[cur.member]
		if !ok || score != cur.score {
			t.Fatalf("dict mismatch for %q: dict=%v (ok=%v) node=%v", cur.member, score, ok, cur.score)
		}
		positions[cur] = idx + 1
		prev = cur
		cur = cur.levels[0].forward
		idx++
	}
	if idx != z.length {
		t.Fatalf("level-0 traversal count (%d) != length (%d)", idx, z.length)
	}
	if z.tail != prev {
		t.Fatalf("tail pointer mismatch: got %v, want %v", z.tail, prev)
	}

	// Verify spans at every active level.
	for lvl := 0; lvl < z.level; lvl++ {
		totalSpan := 0
		pos := 0
		node := z.head
		for node.levels[lvl].forward != nil {
			next := node.levels[lvl].forward
			span := node.levels[lvl].span
			totalSpan += span
			wantPos, ok := positions[next]
			if !ok {
				t.Fatalf("level %d points to node not in level 0: %q", lvl, next.member)
			}
			if pos+span != wantPos {
				t.Fatalf("level %d span mismatch at %q: pos(%d)+span(%d) != %d", lvl, next.member, pos, span, wantPos)
			}
			pos = wantPos
			node = next
		}
		if totalSpan != z.length {
			// Head trailing span is 0 when at tail; total traversed spans must equal last node position.
			if pos != totalSpan {
				t.Fatalf("level %d totalSpan=%d != pos=%d", lvl, totalSpan, pos)
			}
		}
	}

	// Verify ranks match traversal order.
	entries := z.Range(0, -1)
	if len(entries) != z.length {
		t.Fatalf("Range len (%d) != z.length (%d)", len(entries), z.length)
	}
	for i, e := range entries {
		rank, ok := z.Rank(e.Member)
		if !ok || rank != i {
			t.Fatalf("Rank(%q) = (%d, %v), want (%d, true)", e.Member, rank, ok, i)
		}
		revRank, ok := z.RevRank(e.Member)
		if !ok || revRank != z.length-1-i {
			t.Fatalf("RevRank(%q) = (%d, %v), want (%d, true)", e.Member, revRank, ok, z.length-1-i)
		}
	}
}

func TestZSetOrderingRankAndValidation(t *testing.T) {
	z := NewZSet()
	if _, err := z.Add("bad", math.NaN()); !errors.Is(err, ErrInvalidScore) {
		t.Fatalf("expected ErrInvalidScore for NaN, got %v", err)
	}

	// Ties must be broken lexicographically by member bytes.
	adds := []ZSetEntry{
		{Member: "b", Score: 10},
		{Member: "a", Score: 10},
		{Member: "c", Score: -5},
		{Member: "z\x00", Score: math.Copysign(0, -1)}, // -0.0 normalized to +0.0
	}
	for _, a := range adds {
		added, err := z.Add(a.Member, a.Score)
		if err != nil || !added {
			t.Fatalf("Add(%q, %v): added=%v err=%v", a.Member, a.Score, added, err)
		}
	}
	assertZSetInvariants(t, z)

	asc := z.Range(0, -1)
	wantOrder := []string{"c", "z\x00", "a", "b"}
	for i, m := range wantOrder {
		if asc[i].Member != m {
			t.Fatalf("asc[%d] = %q, want %q", i, asc[i].Member, m)
		}
	}

	desc := z.RevRange(0, 1)
	if len(desc) != 2 || desc[0].Member != "b" || desc[1].Member != "a" {
		t.Fatalf("unexpected RevRange(0,1): %+v", desc)
	}

	// Update score and verify re-ordering.
	added, err := z.Add("c", 100)
	if err != nil || added {
		t.Fatalf("expected update added=false, got added=%v err=%v", added, err)
	}
	assertZSetInvariants(t, z)

	if rank, ok := z.Rank("c"); !ok || rank != 3 {
		t.Fatalf("expected c rank 3 after update, got (%d, %v)", rank, ok)
	}

	// IncrBy NaN via +Inf + -Inf must fail without corrupting state.
	_, _ = z.Add("inf", math.Inf(1))
	if _, err := z.IncrBy("inf", math.Inf(-1)); !errors.Is(err, ErrInvalidScore) {
		t.Fatalf("expected ErrInvalidScore on Inf-Inf, got %v", err)
	}
	assertZSetInvariants(t, z)

	cp := z.Clone()
	if !z.Remove("c") {
		t.Fatal("expected Remove(c) true")
	}
	assertZSetInvariants(t, z)
	assertZSetInvariants(t, cp)
	if cp.Card() != z.Card()+1 {
		t.Fatalf("clone mutated: z=%d cp=%d", z.Card(), cp.Card())
	}
}

func FuzzZSetOperations(f *testing.F) {
	f.Add([]byte{0, 1, 2, 3, 4, 5, 6, 7})
	f.Add([]byte{10, 20, 30, 40, 10, 50})

	f.Fuzz(func(t *testing.T, ops []byte) {
		z := NewZSet()
		for i := 0; i+1 < len(ops); i += 2 {
			member := string([]byte{ops[i] % 16})
			score := float64(int8(ops[i+1]))
			switch ops[i] % 3 {
			case 0:
				_, _ = z.Add(member, score)
			case 1:
				z.Remove(member)
			case 2:
				_, _ = z.IncrBy(member, score)
			}
		}
		assertZSetInvariants(t, z)
	})
}

func BenchmarkListPushPop(b *testing.B) {
	l := NewList()
	val := []byte("value")
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		l.PushBack(val)
		_, _ = l.PopFront()
	}
}

func BenchmarkHashSetGet(b *testing.B) {
	h := NewHash()
	val := []byte("value")
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		h.Set("field", val)
		_, _ = h.Get("field")
	}
}

func BenchmarkSetAddContains(b *testing.B) {
	s := NewSet()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s.Add("member")
		_ = s.Contains("member")
	}
}

func BenchmarkZSetAdd(b *testing.B) {
	z := NewZSet()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = z.Add("member", float64(i))
	}
}

func BenchmarkZSetRank(b *testing.B) {
	z := NewZSet()
	for i := 0; i < 1000; i++ {
		_, _ = z.Add(string([]byte{byte(i >> 8), byte(i)}), float64(i))
	}
	target := string([]byte{byte(500 >> 8), byte(500 & 0xff)})
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = z.Rank(target)
	}
}

func BenchmarkZSetRange(b *testing.B) {
	z := NewZSet()
	for i := 0; i < 1000; i++ {
		_, _ = z.Add(string([]byte{byte(i >> 8), byte(i)}), float64(i))
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = z.Range(100, 120)
	}
}
