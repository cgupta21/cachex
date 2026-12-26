// Package expiration provides the min-heap expiration index and bounded
// background expiration worker for CACHEX.
//
// Each scheduled entry carries a monotonic Version so stale heap items left
// behind by overwrites, deletions, or PERSIST never delete newer key state.
package expiration

import "container/heap"

// Item identifies a scheduled key expiration in Unix nanoseconds paired with
// the key's version at scheduling time.
type Item struct {
	Key       string
	ExpiresAt int64
	Version   uint64
}

// MinHeap is a min-heap of expiration Items ordered by earliest ExpiresAt.
type MinHeap struct {
	items []Item
}

// NewMinHeap constructs an empty expiration MinHeap.
func NewMinHeap() *MinHeap {
	return &MinHeap{}
}

// PushItem inserts an expiration Item into the heap.
func (h *MinHeap) PushItem(item Item) {
	heap.Push(h, item)
}

// PopItem removes and returns the earliest expiration Item.
func (h *MinHeap) PopItem() (Item, bool) {
	if len(h.items) == 0 {
		return Item{}, false
	}
	return heap.Pop(h).(Item), true
}

// Peek returns the earliest expiration Item without removing it.
func (h *MinHeap) Peek() (Item, bool) {
	if len(h.items) == 0 {
		return Item{}, false
	}
	return h.items[0], true
}

// Size returns the number of items currently queued in the heap.
func (h *MinHeap) Size() int {
	return len(h.items)
}

// Clear discards all queued items.
func (h *MinHeap) Clear() {
	h.items = nil
}

// Len implements heap.Interface.
func (h *MinHeap) Len() int { return len(h.items) }

// Less implements heap.Interface.
func (h *MinHeap) Less(i, j int) bool { return h.items[i].ExpiresAt < h.items[j].ExpiresAt }

// Swap implements heap.Interface.
func (h *MinHeap) Swap(i, j int) { h.items[i], h.items[j] = h.items[j], h.items[i] }

// Push implements heap.Interface.
func (h *MinHeap) Push(x any) {
	h.items = append(h.items, x.(Item))
}

// Pop implements heap.Interface.
func (h *MinHeap) Pop() any {
	old := h.items
	n := len(old)
	item := old[n-1]
	old[n-1] = Item{}
	h.items = old[:n-1]
	return item
}
