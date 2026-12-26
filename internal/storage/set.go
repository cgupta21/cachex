package storage

// Set is a binary-safe unordered collection of unique string members.
type Set struct {
	members   map[string]struct{}
	dataBytes int64
}

// NewSet constructs an empty Set.
func NewSet() *Set {
	return &Set{
		members: make(map[string]struct{}),
	}
}

// Len returns the cardinality of the set.
func (s *Set) Len() int {
	if s == nil {
		return 0
	}
	return len(s.members)
}

// MemBytes returns the logical memory footprint of the set in bytes.
func (s *Set) MemBytes() int64 {
	if s == nil {
		return 0
	}
	return MemSetOverhead + int64(len(s.members))*MemSetEntryBytes + s.dataBytes
}

// Add inserts member and returns true if it was not already present.
func (s *Set) Add(member string) bool {
	if _, exists := s.members[member]; exists {
		return false
	}
	s.members[member] = struct{}{}
	s.dataBytes += int64(len(member))
	return true
}

// Remove deletes member and returns true if it was present.
func (s *Set) Remove(member string) bool {
	if s == nil {
		return false
	}
	if _, exists := s.members[member]; !exists {
		return false
	}
	delete(s.members, member)
	s.dataBytes -= int64(len(member))
	return true
}

// Contains reports whether member belongs to the set.
func (s *Set) Contains(member string) bool {
	if s == nil {
		return false
	}
	_, exists := s.members[member]
	return exists
}

// Members returns a slice containing all unique members of the set.
func (s *Set) Members() []string {
	if s == nil || len(s.members) == 0 {
		return []string{}
	}
	out := make([]string, 0, len(s.members))
	for m := range s.members {
		out = append(out, m)
	}
	return out
}

// Clone returns a deep copy of the set.
func (s *Set) Clone() *Set {
	if s == nil {
		return nil
	}
	cp := &Set{
		members:   make(map[string]struct{}, len(s.members)),
		dataBytes: s.dataBytes,
	}
	for m := range s.members {
		cp.members[m] = struct{}{}
	}
	return cp
}
