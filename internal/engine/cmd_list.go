package engine

import "cachex/internal/storage"

func listCommands() []Command {
	return []Command{
		{Name: "LPUSH", Summary: "Prepends one or more values to a list.", MinArgs: 2, MaxArgs: -1, Handler: handleLPush},
		{Name: "RPUSH", Summary: "Appends one or more values to a list.", MinArgs: 2, MaxArgs: -1, Handler: handleRPush},
		{Name: "LPOP", Summary: "Removes and returns the first element(s) of a list.", MinArgs: 1, MaxArgs: 2, Handler: handleLPop},
		{Name: "RPOP", Summary: "Removes and returns the last element(s) of a list.", MinArgs: 1, MaxArgs: 2, Handler: handleRPop},
		{Name: "LRANGE", Summary: "Returns the specified elements of a list.", MinArgs: 3, MaxArgs: 3, Handler: handleLRange},
		{Name: "LLEN", Summary: "Returns the length of a list.", MinArgs: 1, MaxArgs: 1, Handler: handleLLen},
		{Name: "LINDEX", Summary: "Returns an element from a list by index.", MinArgs: 2, MaxArgs: 2, Handler: handleLIndex},
		{Name: "LSET", Summary: "Sets the list element at index to value.", MinArgs: 3, MaxArgs: 3, Handler: handleLSet},
	}
}

func wrongTypeErr(cmd string) error {
	return newCommandError(CodeWrongType, cmd, "operation against a key holding the wrong kind of value", ErrWrongType)
}

func handleLPush(store storage.Store, args [][]byte) (Result, error) {
	return pushList(store, "LPUSH", args, true)
}

func handleRPush(store storage.Store, args [][]byte) (Result, error) {
	return pushList(store, "RPUSH", args, false)
}

func pushList(store storage.Store, cmd string, args [][]byte, front bool) (Result, error) {
	var newLen int64
	err := store.MutateKey(string(args[0]), func(current storage.Entry, exists bool) (storage.Entry, bool, bool, error) {
		var list *storage.List
		if !exists {
			list = storage.NewList()
		} else if current.Type != storage.TypeList {
			return storage.Entry{}, false, false, wrongTypeErr(cmd)
		} else {
			list = current.List
		}

		for _, v := range args[1:] {
			if front {
				list.PushFront(v)
			} else {
				list.PushBack(v)
			}
		}
		newLen = int64(list.Len())
		return storage.ListEntry(list), !exists, false, nil
	})
	if err != nil {
		return Result{}, err
	}
	return Integer(newLen), nil
}

func handleLPop(store storage.Store, args [][]byte) (Result, error) {
	return popList(store, "LPOP", args, true)
}

func handleRPop(store storage.Store, args [][]byte) (Result, error) {
	return popList(store, "RPOP", args, false)
}

func popList(store storage.Store, cmd string, args [][]byte, front bool) (Result, error) {
	withCount := len(args) == 2
	count := int64(1)
	if withCount {
		parsed, ok := parseStrictInt64(args[1])
		if !ok || parsed < 0 {
			return Result{}, newCommandError(CodeNotInteger, cmd, "value is out of range, must be positive", ErrNotInteger)
		}
		count = parsed
	}

	var result Result
	err := store.MutateKey(string(args[0]), func(current storage.Entry, exists bool) (storage.Entry, bool, bool, error) {
		if !exists {
			result = NullResult()
			return storage.Entry{}, false, false, nil
		}
		if current.Type != storage.TypeList {
			return storage.Entry{}, false, false, wrongTypeErr(cmd)
		}
		if withCount && count == 0 {
			result = ArrayResult([]Result{})
			return storage.Entry{}, false, false, nil
		}

		list := current.List
		if !withCount {
			var (
				val []byte
				ok  bool
			)
			if front {
				val, ok = list.PopFront()
			} else {
				val, ok = list.PopBack()
			}
			if !ok {
				result = NullResult()
				return storage.Entry{}, false, true, nil
			}
			result = BulkString(val)
			return storage.Entry{}, false, list.Len() == 0, nil
		}

		maxPop := count
		if int64(list.Len()) < maxPop {
			maxPop = int64(list.Len())
		}
		items := make([]Result, 0, int(maxPop))
		for i := int64(0); i < maxPop; i++ {
			var (
				val []byte
				ok  bool
			)
			if front {
				val, ok = list.PopFront()
			} else {
				val, ok = list.PopBack()
			}
			if !ok {
				break
			}
			items = append(items, BulkString(val))
		}
		result = ArrayResult(items)
		return storage.Entry{}, false, list.Len() == 0, nil
	})
	if err != nil {
		return Result{}, err
	}
	return result, nil
}

func handleLRange(store storage.Store, args [][]byte) (Result, error) {
	start, ok := parseStrictInt64(args[1])
	if !ok {
		return Result{}, newCommandError(CodeNotInteger, "LRANGE", "value is not an integer or out of range", ErrNotInteger)
	}
	stop, ok := parseStrictInt64(args[2])
	if !ok {
		return Result{}, newCommandError(CodeNotInteger, "LRANGE", "value is not an integer or out of range", ErrNotInteger)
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
		if entry.Type != storage.TypeList {
			execErr = wrongTypeErr("LRANGE")
			return
		}
		vals := entry.List.Range(int(start), int(stop))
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

func handleLLen(store storage.Store, args [][]byte) (Result, error) {
	var (
		length  int64
		execErr error
	)
	store.ReadKey(string(args[0]), func(entry storage.Entry, exists bool) {
		if !exists {
			return
		}
		if entry.Type != storage.TypeList {
			execErr = wrongTypeErr("LLEN")
			return
		}
		length = int64(entry.List.Len())
	})
	if execErr != nil {
		return Result{}, execErr
	}
	return Integer(length), nil
}

func handleLIndex(store storage.Store, args [][]byte) (Result, error) {
	idx, ok := parseStrictInt64(args[1])
	if !ok {
		return Result{}, newCommandError(CodeNotInteger, "LINDEX", "value is not an integer or out of range", ErrNotInteger)
	}

	var (
		res     = NullResult()
		execErr error
	)
	store.ReadKey(string(args[0]), func(entry storage.Entry, exists bool) {
		if !exists {
			return
		}
		if entry.Type != storage.TypeList {
			execErr = wrongTypeErr("LINDEX")
			return
		}
		val, found := entry.List.Index(int(idx))
		if found {
			res = BulkString(val)
		}
	})
	if execErr != nil {
		return Result{}, execErr
	}
	return res, nil
}

func handleLSet(store storage.Store, args [][]byte) (Result, error) {
	idx, ok := parseStrictInt64(args[1])
	if !ok {
		return Result{}, newCommandError(CodeNotInteger, "LSET", "value is not an integer or out of range", ErrNotInteger)
	}

	err := store.MutateKey(string(args[0]), func(current storage.Entry, exists bool) (storage.Entry, bool, bool, error) {
		if !exists {
			return storage.Entry{}, false, false, newCommandError(CodeNoSuchKey, "LSET", "no such key", ErrNoSuchKey)
		}
		if current.Type != storage.TypeList {
			return storage.Entry{}, false, false, wrongTypeErr("LSET")
		}
		if !current.List.Set(int(idx), args[2]) {
			return storage.Entry{}, false, false, newCommandError(CodeOutOfRange, "LSET", "index out of range", ErrOutOfRange)
		}
		return storage.Entry{}, false, false, nil
	})
	if err != nil {
		return Result{}, err
	}
	return OKResult(), nil
}
