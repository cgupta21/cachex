package storage

// Hash is a binary-safe map of field names to byte-slice values.
type Hash struct {
	fields    map[string][]byte
	dataBytes int64
}

// NewHash constructs an empty Hash.
func NewHash() *Hash {
	return &Hash{
		fields: make(map[string][]byte),
	}
}

// Len returns the number of fields in the hash.
func (h *Hash) Len() int {
	if h == nil {
		return 0
	}
	return len(h.fields)
}

// MemBytes returns the logical memory footprint of the hash in bytes.
func (h *Hash) MemBytes() int64 {
	if h == nil {
		return 0
	}
	return MemHashOverhead + int64(len(h.fields))*MemHashEntryBytes + h.dataBytes
}

// Set stores a defensive copy of val under field. It returns true when field
// was newly inserted and false when an existing field was updated.
func (h *Hash) Set(field string, val []byte) bool {
	prev, exists := h.fields[field]
	if exists {
		h.dataBytes += int64(len(val)) - int64(len(prev))
	} else {
		h.dataBytes += int64(len(field)) + int64(len(val))
	}
	h.fields[field] = cloneBytes(val)
	return !exists
}

// Get returns a defensive copy of field's value if present.
func (h *Hash) Get(field string) ([]byte, bool) {
	if h == nil {
		return nil, false
	}
	val, ok := h.fields[field]
	if !ok {
		return nil, false
	}
	return cloneBytes(val), true
}

// Delete removes field and returns true if it existed.
func (h *Hash) Delete(field string) bool {
	if h == nil {
		return false
	}
	prev, ok := h.fields[field]
	if !ok {
		return false
	}
	h.dataBytes -= int64(len(field)) + int64(len(prev))
	delete(h.fields, field)
	return true
}

// Exists reports whether field exists in the hash.
func (h *Hash) Exists(field string) bool {
	if h == nil {
		return false
	}
	_, ok := h.fields[field]
	return ok
}

// Keys returns all field names in the hash.
func (h *Hash) Keys() []string {
	if h == nil || len(h.fields) == 0 {
		return []string{}
	}
	keys := make([]string, 0, len(h.fields))
	for k := range h.fields {
		keys = append(keys, k)
	}
	return keys
}

// Values returns defensive copies of all field values in the hash.
func (h *Hash) Values() [][]byte {
	if h == nil || len(h.fields) == 0 {
		return [][]byte{}
	}
	vals := make([][]byte, 0, len(h.fields))
	for _, v := range h.fields {
		vals = append(vals, cloneBytes(v))
	}
	return vals
}

// GetAll returns all field-value pairs with defensively copied values.
func (h *Hash) GetAll() []KeyValue {
	if h == nil || len(h.fields) == 0 {
		return []KeyValue{}
	}
	items := make([]KeyValue, 0, len(h.fields))
	for k, v := range h.fields {
		items = append(items, KeyValue{
			Key:   k,
			Value: cloneBytes(v),
		})
	}
	return items
}

// Clone returns a deep copy of the hash.
func (h *Hash) Clone() *Hash {
	if h == nil {
		return nil
	}
	cp := &Hash{
		fields:    make(map[string][]byte, len(h.fields)),
		dataBytes: h.dataBytes,
	}
	for k, v := range h.fields {
		cp.fields[k] = cloneBytes(v)
	}
	return cp
}
