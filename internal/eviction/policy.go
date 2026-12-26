// Package eviction defines supported memory eviction policies and OOM errors
// for CACHEX.
package eviction

import (
	"errors"
	"fmt"
	"strings"
)

// Policy identifies how CACHEX handles writes when logical memory exceeds the
// configured limit.
type Policy string

const (
	PolicyNoEviction     Policy = "noeviction"
	PolicyAllKeysLRU     Policy = "allkeys-lru"
	PolicyAllKeysLFU     Policy = "allkeys-lfu"
	PolicyAllKeysRandom  Policy = "allkeys-random"
	PolicyVolatileLRU    Policy = "volatile-lru"
	PolicyVolatileLFU    Policy = "volatile-lfu"
	PolicyVolatileRandom Policy = "volatile-random"
	PolicyVolatileTTL    Policy = "volatile-ttl"
)

// ErrOOM is returned when a mutation would exceed max_memory_bytes and no
// eligible keys can be evicted to satisfy it.
var ErrOOM = errors.New("OOM command not allowed when used memory > 'maxmemory'")

// ParsePolicy validates and normalizes an eviction policy name.
func ParsePolicy(raw string) (Policy, error) {
	switch Policy(strings.ToLower(strings.TrimSpace(raw))) {
	case PolicyNoEviction:
		return PolicyNoEviction, nil
	case PolicyAllKeysLRU:
		return PolicyAllKeysLRU, nil
	case PolicyAllKeysLFU:
		return PolicyAllKeysLFU, nil
	case PolicyAllKeysRandom:
		return PolicyAllKeysRandom, nil
	case PolicyVolatileLRU:
		return PolicyVolatileLRU, nil
	case PolicyVolatileLFU:
		return PolicyVolatileLFU, nil
	case PolicyVolatileRandom:
		return PolicyVolatileRandom, nil
	case PolicyVolatileTTL:
		return PolicyVolatileTTL, nil
	default:
		return "", fmt.Errorf("unsupported eviction policy %q", raw)
	}
}

// IsVolatileOnly reports whether the policy only evicts keys with an expiration.
func (p Policy) IsVolatileOnly() bool {
	switch p {
	case PolicyVolatileLRU, PolicyVolatileLFU, PolicyVolatileRandom, PolicyVolatileTTL:
		return true
	default:
		return false
	}
}
