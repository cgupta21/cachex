package engine

import (
	"math"
	"strconv"

	"cachex/internal/storage"
)

func hashCommands() []Command {
	return []Command{
		{Name: "HSET", Summary: "Sets one or more field-value pairs in a hash.", MinArgs: 3, MaxArgs: -1, Handler: handleHSet},
		{Name: "HGET", Summary: "Returns the value associated with field in a hash.", MinArgs: 2, MaxArgs: 2, Handler: handleHGet},
		{Name: "HDEL", Summary: "Removes one or more fields from a hash.", MinArgs: 2, MaxArgs: -1, Handler: handleHDel},
		{Name: "HEXISTS", Summary: "Returns whether field exists in a hash.", MinArgs: 2, MaxArgs: 2, Handler: handleHExists},
		{Name: "HGETALL", Summary: "Returns all fields and values in a hash.", MinArgs: 1, MaxArgs: 1, Handler: handleHGetAll},
		{Name: "HLEN", Summary: "Returns the number of fields in a hash.", MinArgs: 1, MaxArgs: 1, Handler: handleHLen},
		{Name: "HKEYS", Summary: "Returns all field names in a hash.", MinArgs: 1, MaxArgs: 1, Handler: handleHKeys},
		{Name: "HVALS", Summary: "Returns all values in a hash.", MinArgs: 1, MaxArgs: 1, Handler: handleHVals},
		{Name: "HINCRBY", Summary: "Increments the integer value of a hash field by the given amount.", MinArgs: 3, MaxArgs: 3, Handler: handleHIncrBy},
	}
}

func handleHSet(store storage.Store, args [][]byte) (Result, error) {
	if (len(args)-1)%2 != 0 {
		return Result{}, newCommandError(CodeWrongArity, "HSET", `wrong number of arguments for "HSET" command`, ErrWrongArity)
	}

	var added int64
	err := store.MutateKey(string(args[0]), func(current storage.Entry, exists bool) (storage.Entry, bool, bool, error) {
		var h *storage.Hash
		if !exists {
			h = storage.NewHash()
		} else if current.Type != storage.TypeHash {
			return storage.Entry{}, false, false, wrongTypeErr("HSET")
		} else {
			h = current.Hash
		}

		for i := 1; i < len(args); i += 2 {
			if h.Set(string(args[i]), args[i+1]) {
				added++
			}
		}
		return storage.HashEntry(h), !exists, false, nil
	})
	if err != nil {
		return Result{}, err
	}
	return Integer(added), nil
}

func handleHGet(store storage.Store, args [][]byte) (Result, error) {
	var (
		res     = NullResult()
		execErr error
	)
	store.ReadKey(string(args[0]), func(entry storage.Entry, exists bool) {
		if !exists {
			return
		}
		if entry.Type != storage.TypeHash {
			execErr = wrongTypeErr("HGET")
			return
		}
		val, ok := entry.Hash.Get(string(args[1]))
		if ok {
			res = BulkString(val)
		}
	})
	if execErr != nil {
		return Result{}, execErr
	}
	return res, nil
}

func handleHDel(store storage.Store, args [][]byte) (Result, error) {
	var removed int64
	err := store.MutateKey(string(args[0]), func(current storage.Entry, exists bool) (storage.Entry, bool, bool, error) {
		if !exists {
			return storage.Entry{}, false, false, nil
		}
		if current.Type != storage.TypeHash {
			return storage.Entry{}, false, false, wrongTypeErr("HDEL")
		}
		for _, field := range args[1:] {
			if current.Hash.Delete(string(field)) {
				removed++
			}
		}
		return storage.Entry{}, false, current.Hash.Len() == 0, nil
	})
	if err != nil {
		return Result{}, err
	}
	return Integer(removed), nil
}

func handleHExists(store storage.Store, args [][]byte) (Result, error) {
	var (
		found   int64
		execErr error
	)
	store.ReadKey(string(args[0]), func(entry storage.Entry, exists bool) {
		if !exists {
			return
		}
		if entry.Type != storage.TypeHash {
			execErr = wrongTypeErr("HEXISTS")
			return
		}
		if entry.Hash.Exists(string(args[1])) {
			found = 1
		}
	})
	if execErr != nil {
		return Result{}, execErr
	}
	return Integer(found), nil
}

func handleHGetAll(store storage.Store, args [][]byte) (Result, error) {
	var (
		items   []Result
		execErr error
	)
	store.ReadKey(string(args[0]), func(entry storage.Entry, exists bool) {
		if !exists {
			items = []Result{}
			return
		}
		if entry.Type != storage.TypeHash {
			execErr = wrongTypeErr("HGETALL")
			return
		}
		pairs := entry.Hash.GetAll()
		items = make([]Result, 0, len(pairs)*2)
		for _, p := range pairs {
			items = append(items, BulkString([]byte(p.Key)), BulkString(p.Value))
		}
	})
	if execErr != nil {
		return Result{}, execErr
	}
	return ArrayResult(items), nil
}

func handleHLen(store storage.Store, args [][]byte) (Result, error) {
	var (
		length  int64
		execErr error
	)
	store.ReadKey(string(args[0]), func(entry storage.Entry, exists bool) {
		if !exists {
			return
		}
		if entry.Type != storage.TypeHash {
			execErr = wrongTypeErr("HLEN")
			return
		}
		length = int64(entry.Hash.Len())
	})
	if execErr != nil {
		return Result{}, execErr
	}
	return Integer(length), nil
}

func handleHKeys(store storage.Store, args [][]byte) (Result, error) {
	var (
		items   []Result
		execErr error
	)
	store.ReadKey(string(args[0]), func(entry storage.Entry, exists bool) {
		if !exists {
			items = []Result{}
			return
		}
		if entry.Type != storage.TypeHash {
			execErr = wrongTypeErr("HKEYS")
			return
		}
		keys := entry.Hash.Keys()
		items = make([]Result, len(keys))
		for i, k := range keys {
			items[i] = BulkString([]byte(k))
		}
	})
	if execErr != nil {
		return Result{}, execErr
	}
	return ArrayResult(items), nil
}

func handleHVals(store storage.Store, args [][]byte) (Result, error) {
	var (
		items   []Result
		execErr error
	)
	store.ReadKey(string(args[0]), func(entry storage.Entry, exists bool) {
		if !exists {
			items = []Result{}
			return
		}
		if entry.Type != storage.TypeHash {
			execErr = wrongTypeErr("HVALS")
			return
		}
		vals := entry.Hash.Values()
		items = make([]Result, len(vals))
		for i, v := range vals {
			items[i] = BulkString(v)
		}
	})
	if execErr != nil {
		return Result{}, execErr
	}
	return ArrayResult(items), nil
}

func handleHIncrBy(store storage.Store, args [][]byte) (Result, error) {
	delta, ok := parseStrictInt64(args[2])
	if !ok {
		return Result{}, newCommandError(CodeNotInteger, "HINCRBY", "value is not an integer or out of range", ErrNotInteger)
	}

	var updated int64
	field := string(args[1])
	err := store.MutateKey(string(args[0]), func(current storage.Entry, exists bool) (storage.Entry, bool, bool, error) {
		var h *storage.Hash
		if !exists {
			h = storage.NewHash()
		} else if current.Type != storage.TypeHash {
			return storage.Entry{}, false, false, wrongTypeErr("HINCRBY")
		} else {
			h = current.Hash
		}

		var val int64
		if raw, ok := h.Get(field); ok {
			parsed, valid := parseStrictInt64(raw)
			if !valid {
				return storage.Entry{}, false, false, newCommandError(CodeNotInteger, "HINCRBY", "hash value is not an integer", ErrNotInteger)
			}
			val = parsed
		}

		if (delta > 0 && val > math.MaxInt64-delta) || (delta < 0 && val < math.MinInt64-delta) {
			return storage.Entry{}, false, false, newCommandError(CodeIntegerOverflow, "HINCRBY", "increment or decrement would overflow", ErrIntegerOverflow)
		}

		updated = val + delta
		h.Set(field, strconv.AppendInt(nil, updated, 10))
		return storage.HashEntry(h), !exists, false, nil
	})
	if err != nil {
		return Result{}, err
	}
	return Integer(updated), nil
}
