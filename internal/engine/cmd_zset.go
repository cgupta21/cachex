package engine

import (
	"math"
	"strconv"
	"strings"

	"cachex/internal/storage"
)

func zsetCommands() []Command {
	return []Command{
		{Name: "ZADD", Summary: "Adds one or more scored members to a sorted set.", MinArgs: 3, MaxArgs: -1, Handler: handleZAdd},
		{Name: "ZREM", Summary: "Removes one or more members from a sorted set.", MinArgs: 2, MaxArgs: -1, Handler: handleZRem},
		{Name: "ZSCORE", Summary: "Returns the score of member in a sorted set.", MinArgs: 2, MaxArgs: 2, Handler: handleZScore},
		{Name: "ZCARD", Summary: "Returns the cardinality of a sorted set.", MinArgs: 1, MaxArgs: 1, Handler: handleZCard},
		{Name: "ZRANK", Summary: "Returns the 0-based ascending rank of member.", MinArgs: 2, MaxArgs: 2, Handler: handleZRank},
		{Name: "ZREVRANK", Summary: "Returns the 0-based descending rank of member.", MinArgs: 2, MaxArgs: 2, Handler: handleZRevRank},
		{Name: "ZRANGE", Summary: "Returns members in a sorted set by ascending rank range.", MinArgs: 3, MaxArgs: 4, Handler: handleZRange},
		{Name: "ZREVRANGE", Summary: "Returns members in a sorted set by descending rank range.", MinArgs: 3, MaxArgs: 4, Handler: handleZRevRange},
		{Name: "ZINCRBY", Summary: "Increments the score of member in a sorted set.", MinArgs: 3, MaxArgs: 3, Handler: handleZIncrBy},
	}
}

func parseScore(cmd string, raw []byte) (float64, error) {
	s := string(raw)
	if len(s) == 0 || strings.TrimSpace(s) != s {
		return 0, newCommandError(CodeNotFloat, cmd, "value is not a valid float", ErrNotFloat)
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) {
		return 0, newCommandError(CodeNotFloat, cmd, "value is not a valid float", ErrNotFloat)
	}
	return f, nil
}

func formatScore(score float64) []byte {
	return strconv.AppendFloat(nil, score, 'g', -1, 64)
}

func handleZAdd(store storage.Store, args [][]byte) (Result, error) {
	if (len(args)-1)%2 != 0 {
		return Result{}, newCommandError(CodeWrongArity, "ZADD", `wrong number of arguments for "ZADD" command`, ErrWrongArity)
	}

	// Validate all scores before mutating so invalid input leaves no partial writes.
	type pair struct {
		score  float64
		member string
	}
	pairs := make([]pair, (len(args)-1)/2)
	for i := 1; i < len(args); i += 2 {
		score, err := parseScore("ZADD", args[i])
		if err != nil {
			return Result{}, err
		}
		pairs[(i-1)/2] = pair{score: score, member: string(args[i+1])}
	}

	var added int64
	err := store.MutateKey(string(args[0]), func(current storage.Entry, exists bool) (storage.Entry, bool, bool, error) {
		var z *storage.ZSet
		if !exists {
			z = storage.NewZSet()
		} else if current.Type != storage.TypeZSet {
			return storage.Entry{}, false, false, wrongTypeErr("ZADD")
		} else {
			z = current.ZSet
		}
		for _, p := range pairs {
			ok, err := z.Add(p.member, p.score)
			if err != nil {
				return storage.Entry{}, false, false, newCommandError(CodeNotFloat, "ZADD", err.Error(), ErrNotFloat)
			}
			if ok {
				added++
			}
		}
		return storage.ZSetEntryVal(z), !exists, false, nil
	})
	if err != nil {
		return Result{}, err
	}
	return Integer(added), nil
}

func handleZRem(store storage.Store, args [][]byte) (Result, error) {
	var removed int64
	err := store.MutateKey(string(args[0]), func(current storage.Entry, exists bool) (storage.Entry, bool, bool, error) {
		if !exists {
			return storage.Entry{}, false, false, nil
		}
		if current.Type != storage.TypeZSet {
			return storage.Entry{}, false, false, wrongTypeErr("ZREM")
		}
		for _, m := range args[1:] {
			if current.ZSet.Remove(string(m)) {
				removed++
			}
		}
		return storage.Entry{}, false, current.ZSet.Card() == 0, nil
	})
	if err != nil {
		return Result{}, err
	}
	return Integer(removed), nil
}

func handleZScore(store storage.Store, args [][]byte) (Result, error) {
	var (
		res     = NullResult()
		execErr error
	)
	store.ReadKey(string(args[0]), func(entry storage.Entry, exists bool) {
		if !exists {
			return
		}
		if entry.Type != storage.TypeZSet {
			execErr = wrongTypeErr("ZSCORE")
			return
		}
		score, ok := entry.ZSet.Score(string(args[1]))
		if ok {
			res = BulkString(formatScore(score))
		}
	})
	if execErr != nil {
		return Result{}, execErr
	}
	return res, nil
}

func handleZCard(store storage.Store, args [][]byte) (Result, error) {
	var (
		card    int64
		execErr error
	)
	store.ReadKey(string(args[0]), func(entry storage.Entry, exists bool) {
		if !exists {
			return
		}
		if entry.Type != storage.TypeZSet {
			execErr = wrongTypeErr("ZCARD")
			return
		}
		card = int64(entry.ZSet.Card())
	})
	if execErr != nil {
		return Result{}, execErr
	}
	return Integer(card), nil
}

func handleZRank(store storage.Store, args [][]byte) (Result, error) {
	return zsetRank(store, "ZRANK", args, false)
}

func handleZRevRank(store storage.Store, args [][]byte) (Result, error) {
	return zsetRank(store, "ZREVRANK", args, true)
}

func zsetRank(store storage.Store, cmd string, args [][]byte, reverse bool) (Result, error) {
	var (
		res     = NullResult()
		execErr error
	)
	store.ReadKey(string(args[0]), func(entry storage.Entry, exists bool) {
		if !exists {
			return
		}
		if entry.Type != storage.TypeZSet {
			execErr = wrongTypeErr(cmd)
			return
		}
		var (
			rank int
			ok   bool
		)
		if reverse {
			rank, ok = entry.ZSet.RevRank(string(args[1]))
		} else {
			rank, ok = entry.ZSet.Rank(string(args[1]))
		}
		if ok {
			res = Integer(int64(rank))
		}
	})
	if execErr != nil {
		return Result{}, execErr
	}
	return res, nil
}

func handleZRange(store storage.Store, args [][]byte) (Result, error) {
	return zsetRange(store, "ZRANGE", args, false)
}

func handleZRevRange(store storage.Store, args [][]byte) (Result, error) {
	return zsetRange(store, "ZREVRANGE", args, true)
}

func zsetRange(store storage.Store, cmd string, args [][]byte, reverse bool) (Result, error) {
	start, ok := parseStrictInt64(args[1])
	if !ok {
		return Result{}, newCommandError(CodeNotInteger, cmd, "value is not an integer or out of range", ErrNotInteger)
	}
	stop, ok := parseStrictInt64(args[2])
	if !ok {
		return Result{}, newCommandError(CodeNotInteger, cmd, "value is not an integer or out of range", ErrNotInteger)
	}

	withScores := false
	if len(args) == 4 {
		if !strings.EqualFold(string(args[3]), "WITHSCORES") {
			return Result{}, newCommandError(CodeInvalidArgument, cmd, "syntax error", ErrInvalidArgument)
		}
		withScores = true
	}

	var (
		items   []Result
		execErr error
	)
	store.ReadKey(string(args[0]), func(entry storage.Entry, exists bool) {
		if !exists {
			items = []Result{}
			return
		}
		if entry.Type != storage.TypeZSet {
			execErr = wrongTypeErr(cmd)
			return
		}
		var entries []storage.ZSetEntry
		if reverse {
			entries = entry.ZSet.RevRange(int(start), int(stop))
		} else {
			entries = entry.ZSet.Range(int(start), int(stop))
		}
		capacity := len(entries)
		if withScores {
			capacity *= 2
		}
		items = make([]Result, 0, capacity)
		for _, e := range entries {
			items = append(items, BulkString([]byte(e.Member)))
			if withScores {
				items = append(items, BulkString(formatScore(e.Score)))
			}
		}
	})
	if execErr != nil {
		return Result{}, execErr
	}
	return ArrayResult(items), nil
}

func handleZIncrBy(store storage.Store, args [][]byte) (Result, error) {
	delta, err := parseScore("ZINCRBY", args[1])
	if err != nil {
		return Result{}, err
	}

	var updated float64
	err = store.MutateKey(string(args[0]), func(current storage.Entry, exists bool) (storage.Entry, bool, bool, error) {
		var z *storage.ZSet
		if !exists {
			z = storage.NewZSet()
		} else if current.Type != storage.TypeZSet {
			return storage.Entry{}, false, false, wrongTypeErr("ZINCRBY")
		} else {
			z = current.ZSet
		}

		next, err := z.IncrBy(string(args[2]), delta)
		if err != nil {
			return storage.Entry{}, false, false, newCommandError(CodeNotFloat, "ZINCRBY", "resulting score is not a number (NaN)", ErrNotFloat)
		}
		updated = next
		return storage.ZSetEntryVal(z), !exists, false, nil
	})
	if err != nil {
		return Result{}, err
	}
	return BulkString(formatScore(updated)), nil
}
