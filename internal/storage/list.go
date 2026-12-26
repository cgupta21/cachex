package storage

// List is a binary-safe doubly-linked list supporting O(1) head/tail pushes and
// pops and O(N) indexed access and ranges.
type List struct {
	head      *listNode
	tail      *listNode
	length    int
	dataBytes int64
}

type listNode struct {
	val  []byte
	prev *listNode
	next *listNode
}

// NewList constructs an empty List.
func NewList() *List {
	return &List{}
}

// Len returns the number of elements in the list.
func (l *List) Len() int {
	if l == nil {
		return 0
	}
	return l.length
}

// MemBytes returns the logical memory footprint of the list in bytes.
func (l *List) MemBytes() int64 {
	if l == nil {
		return 0
	}
	return MemListOverhead + int64(l.length)*MemListNodeBytes + l.dataBytes
}

// PushFront inserts a defensive copy of val at the head of the list.
func (l *List) PushFront(val []byte) {
	node := &listNode{
		val:  cloneBytes(val),
		next: l.head,
	}
	if l.head != nil {
		l.head.prev = node
	} else {
		l.tail = node
	}
	l.head = node
	l.length++
	l.dataBytes += int64(len(val))
}

// PushBack inserts a defensive copy of val at the tail of the list.
func (l *List) PushBack(val []byte) {
	node := &listNode{
		val:  cloneBytes(val),
		prev: l.tail,
	}
	if l.tail != nil {
		l.tail.next = node
	} else {
		l.head = node
	}
	l.tail = node
	l.length++
	l.dataBytes += int64(len(val))
}

// PopFront removes and returns a defensive copy of the head element.
func (l *List) PopFront() ([]byte, bool) {
	if l.head == nil {
		return nil, false
	}
	node := l.head
	l.head = node.next
	if l.head != nil {
		l.head.prev = nil
	} else {
		l.tail = nil
	}
	l.length--
	l.dataBytes -= int64(len(node.val))
	return cloneBytes(node.val), true
}

// PopBack removes and returns a defensive copy of the tail element.
func (l *List) PopBack() ([]byte, bool) {
	if l.tail == nil {
		return nil, false
	}
	node := l.tail
	l.tail = node.prev
	if l.tail != nil {
		l.tail.next = nil
	} else {
		l.head = nil
	}
	l.length--
	l.dataBytes -= int64(len(node.val))
	return cloneBytes(node.val), true
}

func (l *List) nodeAt(index int) *listNode {
	if index < 0 {
		index = l.length + index
	}
	if index < 0 || index >= l.length {
		return nil
	}
	if index < l.length/2 {
		cur := l.head
		for i := 0; i < index; i++ {
			cur = cur.next
		}
		return cur
	}
	cur := l.tail
	for i := l.length - 1; i > index; i-- {
		cur = cur.prev
	}
	return cur
}

// Index returns a defensive copy of the element at index (supports negative
// indexes, where -1 is the last element).
func (l *List) Index(index int) ([]byte, bool) {
	node := l.nodeAt(index)
	if node == nil {
		return nil, false
	}
	return cloneBytes(node.val), true
}

// Set replaces the element at index (supports negative indexes). Returns false
// when index is out of range.
func (l *List) Set(index int, val []byte) bool {
	node := l.nodeAt(index)
	if node == nil {
		return false
	}
	l.dataBytes += int64(len(val)) - int64(len(node.val))
	node.val = cloneBytes(val)
	return true
}

// Range returns defensive copies of elements in [start, stop] inclusive.
// Negative indexes are resolved relative to the end of the list and clamped.
func (l *List) Range(start, stop int) [][]byte {
	if l == nil || l.length == 0 {
		return [][]byte{}
	}
	s, e, ok := clampRange(start, stop, l.length)
	if !ok {
		return [][]byte{}
	}

	out := make([][]byte, 0, e-s+1)
	cur := l.nodeAt(s)
	for i := s; i <= e && cur != nil; i++ {
		out = append(out, cloneBytes(cur.val))
		cur = cur.next
	}
	return out
}

// Clone returns a deep copy of the list.
func (l *List) Clone() *List {
	if l == nil {
		return nil
	}
	cp := NewList()
	for cur := l.head; cur != nil; cur = cur.next {
		cp.PushBack(cur.val)
	}
	return cp
}

func clampRange(start, stop, length int) (int, int, bool) {
	if length <= 0 {
		return 0, 0, false
	}
	if start < 0 {
		start = length + start
	}
	if stop < 0 {
		stop = length + stop
	}
	if start < 0 {
		start = 0
	}
	if stop >= length {
		stop = length - 1
	}
	if start > stop || start >= length {
		return 0, 0, false
	}
	return start, stop, true
}
