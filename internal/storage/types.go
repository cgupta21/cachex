package storage

// ValueType identifies the logical type stored for a key.
type ValueType string

const (
	// TypeNone indicates a key does not exist.
	TypeNone ValueType = "none"
	// TypeString indicates a binary-safe byte string value.
	TypeString ValueType = "string"
	// TypeList indicates a binary-safe doubly-linked list.
	TypeList ValueType = "list"
	// TypeHash indicates a binary-safe field-to-value map.
	TypeHash ValueType = "hash"
	// TypeSet indicates a binary-safe unordered set of unique members.
	TypeSet ValueType = "set"
	// TypeZSet indicates a binary-safe sorted set backed by an indexed skip list.
	TypeZSet ValueType = "zset"
)

// Entry represents a typed value stored in memory.
type Entry struct {
	Type ValueType
	Data []byte
	List *List
	Hash *Hash
	Set  *Set
	ZSet *ZSet
}

// Clone returns a deep copy of Entry with independently allocated payloads.
func (e Entry) Clone() Entry {
	switch e.Type {
	case TypeList:
		return Entry{Type: TypeList, List: e.List.Clone()}
	case TypeHash:
		return Entry{Type: TypeHash, Hash: e.Hash.Clone()}
	case TypeSet:
		return Entry{Type: TypeSet, Set: e.Set.Clone()}
	case TypeZSet:
		return Entry{Type: TypeZSet, ZSet: e.ZSet.Clone()}
	default:
		return Entry{
			Type: e.Type,
			Data: cloneBytes(e.Data),
		}
	}
}

// StringEntry constructs a string Entry holding a defensive copy of data.
func StringEntry(data []byte) Entry {
	return Entry{
		Type: TypeString,
		Data: cloneBytes(data),
	}
}

// ListEntry constructs a list Entry wrapping list.
func ListEntry(list *List) Entry {
	return Entry{Type: TypeList, List: list}
}

// HashEntry constructs a hash Entry wrapping hash.
func HashEntry(hash *Hash) Entry {
	return Entry{Type: TypeHash, Hash: hash}
}

// SetEntry constructs a set Entry wrapping set.
func SetEntry(set *Set) Entry {
	return Entry{Type: TypeSet, Set: set}
}

// ZSetEntryVal constructs a sorted-set Entry wrapping zset.
func ZSetEntryVal(zset *ZSet) Entry {
	return Entry{Type: TypeZSet, ZSet: zset}
}

// KeyValue pairs a binary-safe key with a raw byte value for batch writes.
type KeyValue struct {
	Key   string
	Value []byte
}

// GetResult holds the lookup outcome for a single key in GetMany or ReadKeys.
type GetResult struct {
	Entry Entry
	Found bool
}

// UpdateFunc is invoked under the store's write lock during Update.
//
// current is a defensive copy of the existing entry (zero value when exists is
// false). If err is non-nil or write is false, the store is not modified.
type UpdateFunc func(current Entry, exists bool) (next Entry, write bool, err error)

// MutateFunc is invoked under the store's exclusive write lock during MutateKey.
//
// Unlike Update, current references the live stored collection directly so
// mutations run in O(1)/O(log N) without cloning the whole collection.
// Callbacks must defensively copy any byte slices returned to callers and must
// never retain references to internal collections after returning.
// Returning deleteKey=true removes the key from the store.
type MutateFunc func(current Entry, exists bool) (next Entry, write bool, deleteKey bool, err error)

func cloneBytes(src []byte) []byte {
	if src == nil {
		return nil
	}
	dst := make([]byte, len(src))
	copy(dst, src)
	return dst
}
