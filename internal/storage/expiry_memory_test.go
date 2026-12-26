package storage

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"cachex/internal/eviction"
	"cachex/internal/expiration"
	"cachex/internal/metrics"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func assertMemoryAccounting(t *testing.T, s *MemoryStore) {
	t.Helper()
	s.mu.RLock()
	defer s.mu.RUnlock()
	var sum int64
	for key, entry := range s.data {
		m := s.meta[key]
		hasExp := m != nil && m.hasExpiry
		want := EstimateEntryMemory(key, entry, hasExp)
		if m.memBytes != want {
			t.Fatalf("key %q meta memBytes=%d, want %d", key, m.memBytes, want)
		}
		sum += want
	}
	if s.memUsed != sum {
		t.Fatalf("store memUsed=%d != recomputed sum=%d", s.memUsed, sum)
	}
}

func TestExpirationAcrossAllTypesAndStaleHeapProtection(t *testing.T) {
	clk := newFakeClock()
	m := metrics.New()
	store := NewMemoryStoreWithOptions(StoreOptions{
		Clock:   clk.Now,
		Metrics: m,
	})

	store.Set("str", StringEntry([]byte("hello")))
	l := NewList()
	l.PushBack([]byte("item"))
	store.Set("lst", ListEntry(l))
	h := NewHash()
	h.Set("f", []byte("v"))
	store.Set("hsh", HashEntry(h))
	st := NewSet()
	st.Add("m")
	store.Set("set", SetEntry(st))
	z := NewZSet()
	_, _ = z.Add("m", 1.5)
	store.Set("zst", ZSetEntryVal(z))

	assertMemoryAccounting(t, store)

	// Schedule expirations for all 5 keys.
	for _, k := range []string{"str", "lst", "hsh", "set", "zst"} {
		if !store.SetExpire(k, clk.Now().Add(5*time.Second)) {
			t.Fatalf("SetExpire(%s) failed", k)
		}
	}
	assertMemoryAccounting(t, store)

	// Overwrite "str" without TTL (stale heap item must not delete it).
	store.Set("str", StringEntry([]byte("persisted-by-set")))
	// Persist "lst" (stale heap item must not delete it).
	if !store.Persist("lst") {
		t.Fatal("expected Persist(lst) true")
	}
	assertMemoryAccounting(t, store)

	// Advance past expiry.
	clk.Advance(6 * time.Second)

	// Stale entries for str/lst are skipped; hsh/set/zst are purged.
	removed := store.PurgeExpired(10)
	if removed != 3 {
		t.Fatalf("expected 3 purged expired keys, got %d", removed)
	}
	if _, ok := store.Get("str"); !ok {
		t.Fatal("stale heap entry deleted overwritten key str")
	}
	if store.Type("lst") != TypeList {
		t.Fatal("stale heap entry deleted persisted key lst")
	}
	for _, k := range []string{"hsh", "set", "zst"} {
		if store.Type(k) != TypeNone {
			t.Fatalf("expected expired key %s to be TypeNone", k)
		}
	}
	assertMemoryAccounting(t, store)

	snap := m.Snapshot()
	if snap.ExpiredKeys != 3 {
		t.Fatalf("expected metrics ExpiredKeys=3, got %d", snap.ExpiredKeys)
	}
	if snap.CacheHits != 1 {
		t.Fatalf("expected CacheHits=1, got %d", snap.CacheHits)
	}
}

func TestExpirationWorkerLifecycle(t *testing.T) {
	clk := newFakeClock()
	store := NewMemoryStoreWithOptions(StoreOptions{Clock: clk.Now})
	store.Set("k", StringEntry([]byte("v")))
	store.SetExpire("k", clk.Now().Add(time.Second))
	clk.Advance(2 * time.Second)

	w := expiration.NewWorker(store, 10*time.Millisecond, 16, nil)
	if err := w.Start(context.Background()); err != nil {
		t.Fatalf("Worker.Start: %v", err)
	}
	deadline := time.Now().Add(time.Second)
	for store.Size() != 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if err := w.Stop(context.Background()); err != nil {
		t.Fatalf("Worker.Stop: %v", err)
	}
	if store.Size() != 0 {
		t.Fatalf("expected worker to purge expired key, size=%d", store.Size())
	}
}

func TestEvictionPoliciesDeterministic(t *testing.T) {
	entrySize := EstimateEntryMemory("k1", StringEntry([]byte("val")), false)

	t.Run("noeviction rejects atomically", func(t *testing.T) {
		store := NewMemoryStoreWithOptions(StoreOptions{
			MaxMemoryBytes: entrySize * 2,
			Policy:         eviction.PolicyNoEviction,
		})
		store.Set("k1", StringEntry([]byte("val")))
		store.Set("k2", StringEntry([]byte("val")))
		_, err := store.SetWithOptions("k3", StringEntry([]byte("val")), SetOptions{})
		if !errors.Is(err, eviction.ErrOOM) {
			t.Fatalf("expected ErrOOM, got %v", err)
		}
		if store.Size() != 2 || store.Metrics().Snapshot().EvictedKeys != 0 {
			t.Fatalf("noeviction must not evict keys: size=%d evicted=%d", store.Size(), store.Metrics().Snapshot().EvictedKeys)
		}
		assertMemoryAccounting(t, store)
	})

	t.Run("allkeys-lru evicts least recently used", func(t *testing.T) {
		store := NewMemoryStoreWithOptions(StoreOptions{
			MaxMemoryBytes: entrySize * 2,
			Policy:         eviction.PolicyAllKeysLRU,
		})
		store.Set("k1", StringEntry([]byte("val")))
		store.Set("k2", StringEntry([]byte("val")))
		_, _ = store.Get("k1") // k1 becomes MRU; k2 is LRU
		if _, err := store.SetWithOptions("k3", StringEntry([]byte("val")), SetOptions{}); err != nil {
			t.Fatalf("Set k3 failed: %v", err)
		}
		if _, ok := store.Get("k2"); ok {
			t.Fatal("expected LRU victim k2 to be evicted")
		}
		if _, ok := store.Get("k1"); !ok {
			t.Fatal("expected MRU key k1 to remain")
		}
		assertMemoryAccounting(t, store)
	})

	t.Run("allkeys-lfu evicts least frequently used", func(t *testing.T) {
		store := NewMemoryStoreWithOptions(StoreOptions{
			MaxMemoryBytes: entrySize * 2,
			Policy:         eviction.PolicyAllKeysLFU,
		})
		store.Set("k1", StringEntry([]byte("val")))
		store.Set("k2", StringEntry([]byte("val")))
		_, _ = store.Get("k1")
		_, _ = store.Get("k1")
		if _, err := store.SetWithOptions("k3", StringEntry([]byte("val")), SetOptions{}); err != nil {
			t.Fatalf("Set k3 failed: %v", err)
		}
		if _, ok := store.Get("k2"); ok {
			t.Fatal("expected LFU victim k2 to be evicted")
		}
		assertMemoryAccounting(t, store)
	})

	t.Run("volatile-ttl evicts earliest expiry and preserves persistent keys", func(t *testing.T) {
		clk := newFakeClock()
		expSize := EstimateEntryMemory("v1", StringEntry([]byte("val")), true)
		store := NewMemoryStoreWithOptions(StoreOptions{
			Clock:          clk.Now,
			MaxMemoryBytes: entrySize + expSize*2,
			Policy:         eviction.PolicyVolatileTTL,
		})
		store.Set("p1", StringEntry([]byte("val"))) // persistent
		store.Set("v1", StringEntry([]byte("val")))
		store.Set("v2", StringEntry([]byte("val")))
		store.SetExpire("v1", clk.Now().Add(10*time.Second))
		store.SetExpire("v2", clk.Now().Add(60*time.Second))

		if _, err := store.SetWithOptions("k3", StringEntry([]byte("val")), SetOptions{}); err != nil {
			t.Fatalf("Set k3 failed: %v", err)
		}
		if _, ok := store.Get("v1"); ok {
			t.Fatal("expected volatile-ttl to evict earliest expiring key v1")
		}
		if _, ok := store.Get("p1"); !ok {
			t.Fatal("volatile-ttl must not evict persistent key p1")
		}
		assertMemoryAccounting(t, store)
	})

	t.Run("oversized mutation fails atomically without evicting", func(t *testing.T) {
		store := NewMemoryStoreWithOptions(StoreOptions{
			MaxMemoryBytes: entrySize * 2,
			Policy:         eviction.PolicyAllKeysLRU,
		})
		store.Set("k1", StringEntry([]byte("val")))
		huge := make([]byte, entrySize*4)
		_, err := store.SetWithOptions("big", StringEntry(huge), SetOptions{})
		if !errors.Is(err, eviction.ErrOOM) {
			t.Fatalf("expected ErrOOM for oversized write, got %v", err)
		}
		if _, ok := store.Get("k1"); !ok {
			t.Fatal("oversized rejected write evicted existing key k1")
		}
		if store.Metrics().Snapshot().EvictedKeys != 0 {
			t.Fatal("expected 0 evictions on rejected oversized write")
		}
	})

	t.Run("volatile-lru volatile-lfu volatile-random allkeys-random", func(t *testing.T) {
		for _, pol := range []eviction.Policy{
			eviction.PolicyAllKeysRandom,
			eviction.PolicyVolatileLRU,
			eviction.PolicyVolatileLFU,
			eviction.PolicyVolatileRandom,
		} {
			clk := newFakeClock()
			expSize := EstimateEntryMemory("v1", StringEntry([]byte("val")), true)
			store := NewMemoryStoreWithOptions(StoreOptions{
				Clock:          clk.Now,
				MaxMemoryBytes: entrySize + expSize,
				Policy:         pol,
			})
			store.Set("p1", StringEntry([]byte("val")))
			store.Set("v1", StringEntry([]byte("val")))
			store.SetExpire("v1", clk.Now().Add(30*time.Second))

			if _, err := store.SetWithOptions("n1", StringEntry([]byte("val")), SetOptions{}); err != nil {
				t.Fatalf("policy %s failed: %v", pol, err)
			}
			if pol.IsVolatileOnly() {
				if _, ok := store.Get("p1"); !ok {
					t.Fatalf("policy %s evicted persistent key p1", pol)
				}
			}
			assertMemoryAccounting(t, store)
		}
	})
}

func TestConcurrentExpirationAndMemory(t *testing.T) {
	clk := newFakeClock()
	store := NewMemoryStoreWithOptions(StoreOptions{
		Clock:          clk.Now,
		MaxMemoryBytes: 64 * 1024,
		Policy:         eviction.PolicyAllKeysLRU,
	})

	var wg sync.WaitGroup
	wg.Add(12)
	for g := 0; g < 12; g++ {
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				k := fmt.Sprintf("k-%d-%d", id, i%10)
				_, _ = store.SetWithOptions(k, StringEntry([]byte("payload")), SetOptions{
					HasExpiry: true,
					ExpiresAt: clk.Now().Add(time.Duration(i%5) * time.Second),
				})
				_, _ = store.Get(k)
				if i%10 == 0 {
					store.PurgeExpired(8)
				}
			}
		}(g)
	}
	wg.Wait()
	assertMemoryAccounting(t, store)
}
