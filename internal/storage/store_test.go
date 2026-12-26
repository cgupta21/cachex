package storage

import (
	"bytes"
	"errors"
	"fmt"
	"sync"
	"testing"
)

func TestMemoryStoreBasicOperations(t *testing.T) {
	store := NewMemoryStore()

	if store.Size() != 0 {
		t.Fatalf("expected empty store size 0, got %d", store.Size())
	}
	if _, ok := store.Get("missing"); ok {
		t.Fatal("expected missing key lookup to return false")
	}
	if got := store.Type("missing"); got != TypeNone {
		t.Fatalf("expected missing key type %q, got %q", TypeNone, got)
	}

	store.Set("alpha", StringEntry([]byte("one")))
	store.Set("beta", StringEntry([]byte("two")))

	if store.Size() != 2 {
		t.Fatalf("expected size 2, got %d", store.Size())
	}
	if got := store.Type("alpha"); got != TypeString {
		t.Fatalf("expected type %q, got %q", TypeString, got)
	}

	entry, ok := store.Get("alpha")
	if !ok || !bytes.Equal(entry.Data, []byte("one")) {
		t.Fatalf("unexpected entry for alpha: ok=%v data=%q", ok, entry.Data)
	}

	// Duplicate keys are counted each time they exist (Redis EXISTS semantics).
	if got := store.Exists("alpha", "alpha", "missing", "beta"); got != 3 {
		t.Fatalf("expected Exists count 3, got %d", got)
	}

	if got := store.Delete("alpha", "missing", "alpha"); got != 1 {
		t.Fatalf("expected Delete count 1, got %d", got)
	}
	if store.Size() != 1 {
		t.Fatalf("expected size 1 after delete, got %d", store.Size())
	}

	if removed := store.Flush(); removed != 1 {
		t.Fatalf("expected Flush removed 1, got %d", removed)
	}
	if store.Size() != 0 {
		t.Fatalf("expected size 0 after flush, got %d", store.Size())
	}
}

func TestMemoryStoreBinarySafety(t *testing.T) {
	store := NewMemoryStore()

	cases := []struct {
		name string
		key  string
		val  []byte
	}{
		{name: "empty key and value", key: "", val: []byte{}},
		{name: "null bytes", key: "k\x00with\x00nulls", val: []byte{0x00, 0x01, 0x00, 0xff}},
		{name: "invalid utf8", key: "\xff\xfe\xfd", val: []byte{0x80, 0xc0, 0xfe, 0xff}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store.Set(tc.key, StringEntry(tc.val))
			got, ok := store.Get(tc.key)
			if !ok {
				t.Fatalf("expected key %q to exist", tc.key)
			}
			if !bytes.Equal(got.Data, tc.val) {
				t.Fatalf("value mismatch: got %x, want %x", got.Data, tc.val)
			}
			if tc.val != nil && got.Data == nil {
				t.Fatal("expected non-nil empty slice to remain non-nil")
			}
		})
	}
}

func TestMemoryStoreMutationIsolation(t *testing.T) {
	store := NewMemoryStore()

	// Mutating input after Set must not mutate stored value.
	input := []byte("hello")
	store.Set("k", StringEntry(input))
	input[0] = 'X'

	got, ok := store.Get("k")
	if !ok || string(got.Data) != "hello" {
		t.Fatalf("Set did not isolate input slice: got %q", got.Data)
	}

	// Mutating returned slice from Get must not mutate stored value.
	got.Data[0] = 'Z'
	gotAgain, _ := store.Get("k")
	if string(gotAgain.Data) != "hello" {
		t.Fatalf("Get did not isolate returned slice: got %q", gotAgain.Data)
	}

	// Mutating input after SetMany and output from GetMany must not leak.
	batchVal := []byte("world")
	store.SetMany([]KeyValue{{Key: "m", Value: batchVal}})
	batchVal[0] = 'Q'

	many := store.GetMany([]string{"m", "missing"})
	if !many[0].Found || string(many[0].Entry.Data) != "world" {
		t.Fatalf("SetMany did not isolate input slice: got %q", many[0].Entry.Data)
	}
	if many[1].Found {
		t.Fatal("expected missing key in GetMany to have Found=false")
	}
	many[0].Entry.Data[0] = 'Y'

	afterMany, _ := store.Get("m")
	if string(afterMany.Data) != "world" {
		t.Fatalf("GetMany did not isolate returned slice: got %q", afterMany.Data)
	}

	// Mutating current inside Update without writing must not affect storage.
	err := store.Update("k", func(current Entry, exists bool) (Entry, bool, error) {
		if !exists {
			return Entry{}, false, errors.New("expected key to exist")
		}
		current.Data[0] = '!'
		return current, false, nil
	})
	if err != nil {
		t.Fatalf("unexpected Update error: %v", err)
	}
	afterUpdate, _ := store.Get("k")
	if string(afterUpdate.Data) != "hello" {
		t.Fatalf("Update leaked mutation when write=false: got %q", afterUpdate.Data)
	}
}

func TestMemoryStoreSetManyLastWinsAndEmpty(t *testing.T) {
	store := NewMemoryStore()
	store.SetMany(nil)
	if store.Size() != 0 {
		t.Fatalf("expected size 0 after empty SetMany, got %d", store.Size())
	}

	store.SetMany([]KeyValue{
		{Key: "a", Value: []byte("first")},
		{Key: "b", Value: []byte("beta")},
		{Key: "a", Value: []byte("second")},
	})
	got, _ := store.Get("a")
	if string(got.Data) != "second" {
		t.Fatalf("expected last value to win for duplicate key, got %q", got.Data)
	}
}

func TestMemoryStoreUpdateErrorLeavesStateUnchanged(t *testing.T) {
	store := NewMemoryStore()
	store.Set("k", StringEntry([]byte("original")))

	sentinel := errors.New("abort update")
	err := store.Update("k", func(current Entry, exists bool) (Entry, bool, error) {
		return StringEntry([]byte("mutated")), true, sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("expected sentinel error, got %v", err)
	}

	got, _ := store.Get("k")
	if string(got.Data) != "original" {
		t.Fatalf("expected original value unchanged after error, got %q", got.Data)
	}
}

func TestMemoryStoreConcurrentUpdate(t *testing.T) {
	store := NewMemoryStore()
	const goroutines = 32
	const iterations = 100

	var wg sync.WaitGroup
	wg.Add(goroutines)
	for g := 0; g < goroutines; g++ {
		go func() {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				err := store.Update("counter", func(current Entry, exists bool) (Entry, bool, error) {
					n := 0
					if exists && len(current.Data) > 0 {
						fmt.Sscanf(string(current.Data), "%d", &n)
					}
					return StringEntry([]byte(fmt.Sprintf("%d", n+1))), true, nil
				})
				if err != nil {
					t.Errorf("Update failed: %v", err)
				}
			}
		}()
	}
	wg.Wait()

	got, ok := store.Get("counter")
	if !ok {
		t.Fatal("expected counter key to exist")
	}
	want := fmt.Sprintf("%d", goroutines*iterations)
	if string(got.Data) != want {
		t.Fatalf("lost updates detected: got %q, want %q", got.Data, want)
	}
}

func TestMemoryStoreConcurrentAccess(t *testing.T) {
	store := NewMemoryStore()
	const workers = 16
	const ops = 200

	var wg sync.WaitGroup
	wg.Add(workers)
	for w := 0; w < workers; w++ {
		go func(id int) {
			defer wg.Done()
			for i := 0; i < ops; i++ {
				k := fmt.Sprintf("key-%d", i%16)
				val := []byte(fmt.Sprintf("val-%d-%d", id, i))
				store.Set(k, StringEntry(val))
				_, _ = store.Get(k)
				_ = store.Exists(k, "missing")
				_ = store.Type(k)
				_ = store.Size()
				if i%10 == 0 {
					store.SetMany([]KeyValue{{Key: "m1", Value: val}, {Key: "m2", Value: val}})
					_ = store.GetMany([]string{"m1", "m2"})
				}
				if i%25 == 0 {
					_ = store.Delete(k)
				}
			}
		}(w)
	}
	wg.Wait()
}

func FuzzMemoryStoreSetGet(f *testing.F) {
	f.Add([]byte("key"), []byte("value"))
	f.Add([]byte(""), []byte(""))
	f.Add([]byte("a\x00b"), []byte{0xff, 0x00, 0xfe})

	store := NewMemoryStore()
	f.Fuzz(func(t *testing.T, key, val []byte) {
		k := string(key)
		store.Set(k, StringEntry(val))

		got, ok := store.Get(k)
		if !ok {
			t.Fatalf("key %x not found immediately after Set", key)
		}
		if !bytes.Equal(got.Data, val) {
			t.Fatalf("value mismatch for key %x: got %x, want %x", key, got.Data, val)
		}
		if len(got.Data) > 0 {
			orig := got.Data[0]
			got.Data[0] ^= 0xff
			recheck, _ := store.Get(k)
			if recheck.Data[0] != orig {
				t.Fatalf("mutation leaked into store for key %x", key)
			}
		}
		store.Delete(k)
	})
}

func BenchmarkMemoryStoreSet(b *testing.B) {
	store := NewMemoryStore()
	entry := StringEntry([]byte("benchmark-value"))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		store.Set("bench-key", entry)
	}
}

func BenchmarkMemoryStoreGet(b *testing.B) {
	store := NewMemoryStore()
	store.Set("bench-key", StringEntry([]byte("benchmark-value")))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = store.Get("bench-key")
	}
}

func BenchmarkMemoryStoreSetMany(b *testing.B) {
	store := NewMemoryStore()
	items := []KeyValue{
		{Key: "k1", Value: []byte("v1")},
		{Key: "k2", Value: []byte("v2")},
		{Key: "k3", Value: []byte("v3")},
		{Key: "k4", Value: []byte("v4")},
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		store.SetMany(items)
	}
}

func BenchmarkMemoryStoreGetMany(b *testing.B) {
	store := NewMemoryStore()
	keys := []string{"k1", "k2", "k3", "k4"}
	store.SetMany([]KeyValue{
		{Key: "k1", Value: []byte("v1")},
		{Key: "k2", Value: []byte("v2")},
		{Key: "k3", Value: []byte("v3")},
		{Key: "k4", Value: []byte("v4")},
	})
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = store.GetMany(keys)
	}
}

func BenchmarkMemoryStoreUpdate(b *testing.B) {
	store := NewMemoryStore()
	val := StringEntry([]byte("updated"))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = store.Update("bench-key", func(Entry, bool) (Entry, bool, error) {
			return val, true, nil
		})
	}
}
