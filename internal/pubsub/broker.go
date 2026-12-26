// Package pubsub implements a standalone, binary-safe in-memory
// Publish/Subscribe broker with channel and pattern subscriptions, bounded
// per-subscriber delivery queues, and non-blocking slow-client handling.
//
// Pub/Sub messages are ephemeral and are never persisted to AOF or snapshots.
package pubsub

import (
	"sort"
	"sync"
	"sync/atomic"
)

// DefaultQueueSize is the default bounded delivery queue size per subscriber.
const DefaultQueueSize = 64

// Message represents a delivered Pub/Sub notification.
type Message struct {
	Kind    string // "message" or "pmessage"
	Pattern string // populated when Kind == "pmessage"
	Channel string
	Payload []byte
}

// ChannelCount pairs a channel name with its active subscriber count.
type ChannelCount struct {
	Channel string
	Count   int64
}

// Subscriber represents a single connected Pub/Sub client.
type Subscriber struct {
	ID       uint64
	Queue    chan Message
	Dropped  atomic.Int64
	channels map[string]struct{}
	patterns map[string]struct{}
	closed   bool
}

// SubscriptionCount returns the total number of active channel and pattern
// subscriptions held by sub. (Must be queried through Broker.SubscriptionCount
// for concurrency safety.)
func (s *Subscriber) countLocked() int {
	return len(s.channels) + len(s.patterns)
}

// Broker routes published messages to matching channel and pattern subscribers.
type Broker struct {
	mu        sync.RWMutex
	queueSize int
	nextID    atomic.Uint64
	channels  map[string]map[uint64]*Subscriber
	patterns  map[string]map[uint64]*Subscriber
	subs      map[uint64]*Subscriber
}

// NewBroker creates an empty Broker with the given bounded queue size.
func NewBroker(queueSize int) *Broker {
	if queueSize <= 0 {
		queueSize = DefaultQueueSize
	}
	return &Broker{
		queueSize: queueSize,
		channels:  make(map[string]map[uint64]*Subscriber),
		patterns:  make(map[string]map[uint64]*Subscriber),
		subs:      make(map[uint64]*Subscriber),
	}
}

// NewSubscriber creates and registers a new Subscriber with a bounded queue.
func (b *Broker) NewSubscriber() *Subscriber {
	sub := &Subscriber{
		ID:       b.nextID.Add(1),
		Queue:    make(chan Message, b.queueSize),
		channels: make(map[string]struct{}),
		patterns: make(map[string]struct{}),
	}
	b.mu.Lock()
	b.subs[sub.ID] = sub
	b.mu.Unlock()
	return sub
}

// SubscriptionCount returns the total active channel + pattern subscriptions.
func (b *Broker) SubscriptionCount(sub *Subscriber) int {
	b.mu.RLock()
	n := sub.countLocked()
	b.mu.RUnlock()
	return n
}

// Subscribe subscribes sub to channels and returns the subscriber's resulting
// total subscription count after each channel.
func (b *Broker) Subscribe(sub *Subscriber, channels ...string) []int {
	b.mu.Lock()
	defer b.mu.Unlock()
	counts := make([]int, len(channels))
	if sub.closed {
		return counts
	}
	for i, ch := range channels {
		sub.channels[ch] = struct{}{}
		cm := b.channels[ch]
		if cm == nil {
			cm = make(map[uint64]*Subscriber)
			b.channels[ch] = cm
		}
		cm[sub.ID] = sub
		counts[i] = sub.countLocked()
	}
	return counts
}

// Unsubscribe removes sub from channels (or all channels when none are given)
// and returns the unsubscribed channel names and resulting total counts.
func (b *Broker) Unsubscribe(sub *Subscriber, channels ...string) ([]string, []int) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if len(channels) == 0 {
		channels = make([]string, 0, len(sub.channels))
		for ch := range sub.channels {
			channels = append(channels, ch)
		}
		sort.Strings(channels)
	}
	if len(channels) == 0 {
		return []string{""}, []int{sub.countLocked()}
	}

	counts := make([]int, len(channels))
	for i, ch := range channels {
		delete(sub.channels, ch)
		if cm := b.channels[ch]; cm != nil {
			delete(cm, sub.ID)
			if len(cm) == 0 {
				delete(b.channels, ch)
			}
		}
		counts[i] = sub.countLocked()
	}
	return channels, counts
}

// PSubscribe subscribes sub to glob patterns and returns the resulting total
// subscription count after each pattern.
func (b *Broker) PSubscribe(sub *Subscriber, patterns ...string) []int {
	b.mu.Lock()
	defer b.mu.Unlock()
	counts := make([]int, len(patterns))
	if sub.closed {
		return counts
	}
	for i, pat := range patterns {
		sub.patterns[pat] = struct{}{}
		pm := b.patterns[pat]
		if pm == nil {
			pm = make(map[uint64]*Subscriber)
			b.patterns[pat] = pm
		}
		pm[sub.ID] = sub
		counts[i] = sub.countLocked()
	}
	return counts
}

// PUnsubscribe removes sub from patterns (or all patterns when none are given)
// and returns the unsubscribed pattern names and resulting total counts.
func (b *Broker) PUnsubscribe(sub *Subscriber, patterns ...string) ([]string, []int) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if len(patterns) == 0 {
		patterns = make([]string, 0, len(sub.patterns))
		for pat := range sub.patterns {
			patterns = append(patterns, pat)
		}
		sort.Strings(patterns)
	}
	if len(patterns) == 0 {
		return []string{""}, []int{sub.countLocked()}
	}

	counts := make([]int, len(patterns))
	for i, pat := range patterns {
		delete(sub.patterns, pat)
		if pm := b.patterns[pat]; pm != nil {
			delete(pm, sub.ID)
			if len(pm) == 0 {
				delete(b.patterns, pat)
			}
		}
		counts[i] = sub.countLocked()
	}
	return patterns, counts
}

// RemoveSubscriber removes all channel/pattern subscriptions for sub and closes
// its delivery queue.
func (b *Broker) RemoveSubscriber(sub *Subscriber) {
	if sub == nil {
		return
	}
	b.mu.Lock()
	if sub.closed {
		b.mu.Unlock()
		return
	}
	sub.closed = true
	for ch := range sub.channels {
		if cm := b.channels[ch]; cm != nil {
			delete(cm, sub.ID)
			if len(cm) == 0 {
				delete(b.channels, ch)
			}
		}
	}
	for pat := range sub.patterns {
		if pm := b.patterns[pat]; pm != nil {
			delete(pm, sub.ID)
			if len(pm) == 0 {
				delete(b.patterns, pat)
			}
		}
	}
	clear(sub.channels)
	clear(sub.patterns)
	delete(b.subs, sub.ID)
	close(sub.Queue)
	b.mu.Unlock()
}

// Publish delivers a defensive copy of payload to all matching channel and
// pattern subscribers without blocking. If a subscriber's queue is full, the
// message is dropped for that slow client and sub.Dropped is incremented.
func (b *Broker) Publish(channel string, payload []byte) int64 {
	copied := make([]byte, len(payload))
	copy(copied, payload)

	var receivers int64
	b.mu.RLock()
	if cm := b.channels[channel]; cm != nil {
		for _, sub := range cm {
			if sub.closed {
				continue
			}
			receivers++
			msg := Message{
				Kind:    "message",
				Channel: channel,
				Payload: copied,
			}
			select {
			case sub.Queue <- msg:
			default:
				sub.Dropped.Add(1)
			}
		}
	}
	for pat, pm := range b.patterns {
		if !MatchPattern(pat, channel) {
			continue
		}
		for _, sub := range pm {
			if sub.closed {
				continue
			}
			receivers++
			msg := Message{
				Kind:    "pmessage",
				Pattern: pat,
				Channel: channel,
				Payload: copied,
			}
			select {
			case sub.Queue <- msg:
			default:
				sub.Dropped.Add(1)
			}
		}
	}
	b.mu.RUnlock()
	return receivers
}

// Channels returns sorted active channel names matching pattern (all active
// channels when pattern is empty).
func (b *Broker) Channels(pattern string) []string {
	b.mu.RLock()
	out := make([]string, 0, len(b.channels))
	for ch, cm := range b.channels {
		if len(cm) == 0 {
			continue
		}
		if pattern == "" || MatchPattern(pattern, ch) {
			out = append(out, ch)
		}
	}
	b.mu.RUnlock()
	sort.Strings(out)
	return out
}

// NumSub returns the subscriber count for each requested channel.
func (b *Broker) NumSub(channels ...string) []ChannelCount {
	b.mu.RLock()
	out := make([]ChannelCount, len(channels))
	for i, ch := range channels {
		out[i] = ChannelCount{
			Channel: ch,
			Count:   int64(len(b.channels[ch])),
		}
	}
	b.mu.RUnlock()
	return out
}

// NumPat returns the total number of pattern subscriptions across all clients.
func (b *Broker) NumPat() int64 {
	b.mu.RLock()
	var total int64
	for _, pm := range b.patterns {
		total += int64(len(pm))
	}
	b.mu.RUnlock()
	return total
}

// MatchPattern performs binary-safe Redis-style glob matching supporting '*',
// '?', '[abc]', '[^abc]'/'[!abc]', and '\' escapes.
func MatchPattern(pattern, s string) bool {
	return matchBytes([]byte(pattern), []byte(s))
}

func matchBytes(pat, str []byte) bool {
	pi, si := 0, 0
	starIdx := -1
	matchIdx := 0

	for si < len(str) {
		if pi < len(pat) && pat[pi] == '*' {
			starIdx = pi
			matchIdx = si
			pi++
			continue
		}
		if pi < len(pat) && pat[pi] == '\\' && pi+1 < len(pat) {
			if pat[pi+1] == str[si] {
				pi += 2
				si++
				continue
			}
		} else if pi < len(pat) && (pat[pi] == '?' || pat[pi] == str[si]) {
			pi++
			si++
			continue
		} else if pi < len(pat) && pat[pi] == '[' {
			if matched, nextPI := matchClass(pat[pi+1:], str[si]); matched {
				pi += 1 + nextPI
				si++
				continue
			}
		}
		if starIdx != -1 {
			pi = starIdx + 1
			matchIdx++
			si = matchIdx
			continue
		}
		return false
	}

	for pi < len(pat) && pat[pi] == '*' {
		pi++
	}
	return pi == len(pat)
}

func matchClass(pat []byte, ch byte) (bool, int) {
	i := 0
	negate := false
	if i < len(pat) && (pat[i] == '^' || pat[i] == '!') {
		negate = true
		i++
	}
	matched := false
	for i < len(pat) && pat[i] != ']' {
		if pat[i] == '\\' && i+1 < len(pat) {
			if pat[i+1] == ch {
				matched = true
			}
			i += 2
			continue
		}
		if i+2 < len(pat) && pat[i+1] == '-' && pat[i+2] != ']' {
			if ch >= pat[i] && ch <= pat[i+2] {
				matched = true
			}
			i += 3
			continue
		}
		if pat[i] == ch {
			matched = true
		}
		i++
	}
	if i >= len(pat) || pat[i] != ']' {
		return false, 0
	}
	if negate {
		matched = !matched
	}
	return matched, i + 1
}
