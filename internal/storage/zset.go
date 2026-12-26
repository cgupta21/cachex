package storage

import (
	"errors"
	"math"
	"math/rand"
)

const (
	zsetMaxLevel = 32
	zsetProb     = 0.25
)

// ErrInvalidScore is returned when a sorted-set score is NaN.
var ErrInvalidScore = errors.New("score is not a valid float")

// ZSetEntry pairs a binary-safe member with its floating-point score.
type ZSetEntry struct {
	Member string
	Score  float64
}

type skipLevel struct {
	forward *skipNode
	span    int
}

type skipNode struct {
	member   string
	score    float64
	backward *skipNode
	levels   []skipLevel
}

// ZSet is a sorted set backed by an indexed skip list and a member lookup map.
// Members are ordered deterministically by ascending score, with ties broken
// lexicographically by member bytes.
type ZSet struct {
	dict      map[string]float64
	head      *skipNode
	tail      *skipNode
	length    int
	level     int
	rng       *rand.Rand
	dataBytes int64
}

// NewZSet constructs an empty ZSet with a local PRNG for race-free use.
func NewZSet() *ZSet {
	return &ZSet{
		dict:  make(map[string]float64),
		head:  &skipNode{levels: make([]skipLevel, zsetMaxLevel)},
		level: 1,
		rng:   rand.New(rand.NewSource(1)),
	}
}

// Card returns the number of members in the sorted set.
func (z *ZSet) Card() int {
	if z == nil {
		return 0
	}
	return z.length
}

// MemBytes returns the logical memory footprint of the sorted set in bytes.
func (z *ZSet) MemBytes() int64 {
	if z == nil {
		return 0
	}
	return MemZSetOverhead + int64(z.length)*MemZSetNodeBytes + z.dataBytes
}

// Score returns the score of member if present.
func (z *ZSet) Score(member string) (float64, bool) {
	if z == nil {
		return 0, false
	}
	score, ok := z.dict[member]
	return score, ok
}

// Add inserts or updates member with score. It returns true when member was
// newly added and false when updated (or unchanged). NaN scores are rejected.
func (z *ZSet) Add(member string, score float64) (bool, error) {
	if math.IsNaN(score) {
		return false, ErrInvalidScore
	}
	// Normalize -0.0 to +0.0 for deterministic comparisons and formatting.
	if score == 0 {
		score = 0
	}

	if oldScore, exists := z.dict[member]; exists {
		if oldScore == score {
			return false, nil
		}
		z.deleteNode(oldScore, member)
		z.insertNode(score, member)
		z.dict[member] = score
		return false, nil
	}

	z.insertNode(score, member)
	z.dict[member] = score
	z.dataBytes += int64(len(member))
	return true, nil
}

// IncrBy adds delta to member's score (treating missing members as 0) and
// returns the resulting score. NaN deltas or NaN results are rejected.
func (z *ZSet) IncrBy(member string, delta float64) (float64, error) {
	if math.IsNaN(delta) {
		return 0, ErrInvalidScore
	}

	oldScore, exists := z.dict[member]
	nextScore := delta
	if exists {
		nextScore = oldScore + delta
	}
	if math.IsNaN(nextScore) {
		return 0, ErrInvalidScore
	}
	if nextScore == 0 {
		nextScore = 0
	}

	if exists {
		if oldScore != nextScore {
			z.deleteNode(oldScore, member)
			z.insertNode(nextScore, member)
			z.dict[member] = nextScore
		}
		return nextScore, nil
	}

	z.insertNode(nextScore, member)
	z.dict[member] = nextScore
	z.dataBytes += int64(len(member))
	return nextScore, nil
}

// Remove deletes member from the sorted set and returns true if it existed.
func (z *ZSet) Remove(member string) bool {
	if z == nil {
		return false
	}
	score, exists := z.dict[member]
	if !exists {
		return false
	}
	z.deleteNode(score, member)
	delete(z.dict, member)
	z.dataBytes -= int64(len(member))
	return true
}

// Rank returns the 0-based ascending rank of member.
func (z *ZSet) Rank(member string) (int, bool) {
	if z == nil {
		return 0, false
	}
	score, exists := z.dict[member]
	if !exists {
		return 0, false
	}
	return z.getRank(score, member)
}

// RevRank returns the 0-based descending rank of member.
func (z *ZSet) RevRank(member string) (int, bool) {
	rank, ok := z.Rank(member)
	if !ok {
		return 0, false
	}
	return z.length - 1 - rank, true
}

// Range returns members in ascending order for the inclusive [start, stop]
// range (supporting negative indexes).
func (z *ZSet) Range(start, stop int) []ZSetEntry {
	if z == nil || z.length == 0 {
		return []ZSetEntry{}
	}
	s, e, ok := clampRange(start, stop, z.length)
	if !ok {
		return []ZSetEntry{}
	}

	out := make([]ZSetEntry, 0, e-s+1)
	cur := z.getByRank(s)
	for i := s; i <= e && cur != nil; i++ {
		out = append(out, ZSetEntry{Member: cur.member, Score: cur.score})
		cur = cur.levels[0].forward
	}
	return out
}

// RevRange returns members in descending order for the inclusive [start, stop]
// range (supporting negative indexes).
func (z *ZSet) RevRange(start, stop int) []ZSetEntry {
	if z == nil || z.length == 0 {
		return []ZSetEntry{}
	}
	s, e, ok := clampRange(start, stop, z.length)
	if !ok {
		return []ZSetEntry{}
	}

	out := make([]ZSetEntry, 0, e-s+1)
	cur := z.getByRank(z.length - 1 - s)
	for i := s; i <= e && cur != nil; i++ {
		out = append(out, ZSetEntry{Member: cur.member, Score: cur.score})
		cur = cur.backward
	}
	return out
}

// Clone returns a deep copy of the sorted set.
func (z *ZSet) Clone() *ZSet {
	if z == nil {
		return nil
	}
	cp := NewZSet()
	for cur := z.head.levels[0].forward; cur != nil; cur = cur.levels[0].forward {
		cp.insertNode(cur.score, cur.member)
		cp.dict[cur.member] = cur.score
		cp.dataBytes += int64(len(cur.member))
	}
	return cp
}

func (z *ZSet) randomLevel() int {
	lvl := 1
	for lvl < zsetMaxLevel && z.rng.Float64() < zsetProb {
		lvl++
	}
	return lvl
}

func zsetLess(scoreA float64, memberA string, scoreB float64, memberB string) bool {
	if scoreA != scoreB {
		return scoreA < scoreB
	}
	return memberA < memberB
}

func (z *ZSet) insertNode(score float64, member string) *skipNode {
	var update [zsetMaxLevel]*skipNode
	var rank [zsetMaxLevel]int

	x := z.head
	for i := z.level - 1; i >= 0; i-- {
		if i == z.level-1 {
			rank[i] = 0
		} else {
			rank[i] = rank[i+1]
		}
		for x.levels[i].forward != nil &&
			zsetLess(x.levels[i].forward.score, x.levels[i].forward.member, score, member) {
			rank[i] += x.levels[i].span
			x = x.levels[i].forward
		}
		update[i] = x
	}

	lvl := z.randomLevel()
	if lvl > z.level {
		for i := z.level; i < lvl; i++ {
			rank[i] = 0
			update[i] = z.head
			update[i].levels[i].span = z.length
		}
		z.level = lvl
	}

	node := &skipNode{
		member: member,
		score:  score,
		levels: make([]skipLevel, lvl),
	}
	for i := 0; i < lvl; i++ {
		node.levels[i].forward = update[i].levels[i].forward
		update[i].levels[i].forward = node

		node.levels[i].span = update[i].levels[i].span - (rank[0] - rank[i])
		update[i].levels[i].span = (rank[0] - rank[i]) + 1
	}

	// Increment span for untouched levels above lvl.
	for i := lvl; i < z.level; i++ {
		update[i].levels[i].span++
	}

	if update[0] != z.head {
		node.backward = update[0]
	}
	if node.levels[0].forward != nil {
		node.levels[0].forward.backward = node
	} else {
		z.tail = node
	}

	z.length++
	return node
}

func (z *ZSet) deleteNode(score float64, member string) bool {
	var update [zsetMaxLevel]*skipNode

	x := z.head
	for i := z.level - 1; i >= 0; i-- {
		for x.levels[i].forward != nil &&
			zsetLess(x.levels[i].forward.score, x.levels[i].forward.member, score, member) {
			x = x.levels[i].forward
		}
		update[i] = x
	}

	target := x.levels[0].forward
	if target == nil || target.score != score || target.member != member {
		return false
	}

	for i := 0; i < z.level; i++ {
		if update[i].levels[i].forward == target {
			update[i].levels[i].span += target.levels[i].span - 1
			update[i].levels[i].forward = target.levels[i].forward
		} else {
			update[i].levels[i].span--
		}
	}

	if target.levels[0].forward != nil {
		target.levels[0].forward.backward = target.backward
	} else {
		z.tail = target.backward
	}

	for z.level > 1 && z.head.levels[z.level-1].forward == nil {
		z.level--
	}

	z.length--
	return true
}

func (z *ZSet) getRank(score float64, member string) (int, bool) {
	rank := 0
	x := z.head
	for i := z.level - 1; i >= 0; i-- {
		for x.levels[i].forward != nil &&
			(x.levels[i].forward.score < score ||
				(x.levels[i].forward.score == score && x.levels[i].forward.member <= member)) {
			rank += x.levels[i].span
			x = x.levels[i].forward
		}
		if x != z.head && x.score == score && x.member == member {
			return rank - 1, true
		}
	}
	return 0, false
}

func (z *ZSet) getByRank(rank int) *skipNode {
	if rank < 0 || rank >= z.length {
		return nil
	}
	target := rank + 1
	traversed := 0
	x := z.head
	for i := z.level - 1; i >= 0; i-- {
		for x.levels[i].forward != nil && traversed+x.levels[i].span <= target {
			traversed += x.levels[i].span
			x = x.levels[i].forward
		}
		if traversed == target {
			return x
		}
	}
	return nil
}
