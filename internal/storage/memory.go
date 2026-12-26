package storage

// Logical memory overhead constants used for deterministic, incremental
// accounting. Logical memory estimates data and metadata footprint and is
// distinct from actual Go heap / GC runtime memory usage.
const (
	MemEntryOverhead  int64 = 64
	MemExpiryOverhead int64 = 24
	MemListOverhead   int64 = 32
	MemListNodeBytes  int64 = 32
	MemHashOverhead   int64 = 48
	MemHashEntryBytes int64 = 32
	MemSetOverhead    int64 = 48
	MemSetEntryBytes  int64 = 24
	MemZSetOverhead   int64 = 64
	MemZSetNodeBytes  int64 = 64
)

// EstimateEntryMemory computes the logical memory footprint of key, entry, and
// optional expiration metadata in bytes.
func EstimateEntryMemory(key string, entry Entry, hasExpiry bool) int64 {
	total := MemEntryOverhead + int64(len(key))
	if hasExpiry {
		total += MemExpiryOverhead
	}
	switch entry.Type {
	case TypeString:
		total += int64(len(entry.Data))
	case TypeList:
		total += entry.List.MemBytes()
	case TypeHash:
		total += entry.Hash.MemBytes()
	case TypeSet:
		total += entry.Set.MemBytes()
	case TypeZSet:
		total += entry.ZSet.MemBytes()
	}
	return total
}
