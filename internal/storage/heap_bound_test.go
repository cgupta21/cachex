package storage

import (
	"testing"
	"time"
)

func TestExpirationHeapBoundedUnderRepeatedTTLUpdates(t *testing.T) {
	clk := newFakeClock()
	store := NewMemoryStoreWithOptions(StoreOptions{Clock: clk.Now})
	store.Set("hot", StringEntry([]byte("value")))

	for i := 1; i <= 2000; i++ {
		if !store.SetExpire("hot", clk.Now().Add(time.Duration(i)*time.Second)) {
			t.Fatalf("SetExpire iteration %d failed", i)
		}
	}

	heapSize := store.ExpHeapSize()
	maxExpected := 1*2 + 64
	if heapSize > maxExpected {
		t.Fatalf("expiration heap grew unbounded under repeated TTL updates: got %d, max expected %d", heapSize, maxExpected)
	}
}
