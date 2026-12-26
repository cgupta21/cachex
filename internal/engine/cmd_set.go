package engine

import "cachex/internal/storage"

func setCommands() []Command {
	return []Command{
		{Name: "SADD", Summary: "Adds one or more members to a set.", MinArgs: 2, MaxArgs: -1, Handler: handleSAdd},
		{Name: "SREM", Summary: "Removes one or more members from a set.", MinArgs: 2, MaxArgs: -1, Handler: handleSRem},
		{Name: "SISMEMBER", Summary: "Returns whether member belongs to a set.", MinArgs: 2, MaxArgs: 2, Handler: handleSIsMember},
		{Name: "SMEMBERS", Summary: "Returns all members of a set.", MinArgs: 1, MaxArgs: 1, Handler: handleSMembers},
		{Name: "SCARD", Summary: "Returns the cardinality of a set.", MinArgs: 1, MaxArgs: 1, Handler: handleSCard},
		{Name: "SUNION", Summary: "Returns the union of all given sets atomically.", MinArgs: 1, MaxArgs: -1, Handler: handleSUnion},
		{Name: "SINTER", Summary: "Returns the intersection of all given sets atomically.", MinArgs: 1, MaxArgs: -1, Handler: handleSInter},
		{Name: "SDIFF", Summary: "Returns the difference between the first set and all successive sets atomically.", MinArgs: 1, MaxArgs: -1, Handler: handleSDiff},
	}
}

func handleSAdd(store storage.Store, args [][]byte) (Result, error) {
	var added int64
	err := store.MutateKey(string(args[0]), func(current storage.Entry, exists bool) (storage.Entry, bool, bool, error) {
		var s *storage.Set
		if !exists {
			s = storage.NewSet()
		} else if current.Type != storage.TypeSet {
			return storage.Entry{}, false, false, wrongTypeErr("SADD")
		} else {
			s = current.Set
		}
		for _, m := range args[1:] {
			if s.Add(string(m)) {
				added++
			}
		}
		return storage.SetEntry(s), !exists, false, nil
	})
	if err != nil {
		return Result{}, err
	}
	return Integer(added), nil
}

func handleSRem(store storage.Store, args [][]byte) (Result, error) {
	var removed int64
	err := store.MutateKey(string(args[0]), func(current storage.Entry, exists bool) (storage.Entry, bool, bool, error) {
		if !exists {
			return storage.Entry{}, false, false, nil
		}
		if current.Type != storage.TypeSet {
			return storage.Entry{}, false, false, wrongTypeErr("SREM")
		}
		for _, m := range args[1:] {
			if current.Set.Remove(string(m)) {
				removed++
			}
		}
		return storage.Entry{}, false, current.Set.Len() == 0, nil
	})
	if err != nil {
		return Result{}, err
	}
	return Integer(removed), nil
}

func handleSIsMember(store storage.Store, args [][]byte) (Result, error) {
	var (
		found   int64
		execErr error
	)
	store.ReadKey(string(args[0]), func(entry storage.Entry, exists bool) {
		if !exists {
			return
		}
		if entry.Type != storage.TypeSet {
			execErr = wrongTypeErr("SISMEMBER")
			return
		}
		if entry.Set.Contains(string(args[1])) {
			found = 1
		}
	})
	if execErr != nil {
		return Result{}, execErr
	}
	return Integer(found), nil
}

func handleSMembers(store storage.Store, args [][]byte) (Result, error) {
	var (
		items   []Result
		execErr error
	)
	store.ReadKey(string(args[0]), func(entry storage.Entry, exists bool) {
		if !exists {
			items = []Result{}
			return
		}
		if entry.Type != storage.TypeSet {
			execErr = wrongTypeErr("SMEMBERS")
			return
		}
		members := entry.Set.Members()
		items = make([]Result, len(members))
		for i, m := range members {
			items[i] = BulkString([]byte(m))
		}
	})
	if execErr != nil {
		return Result{}, execErr
	}
	return ArrayResult(items), nil
}

func handleSCard(store storage.Store, args [][]byte) (Result, error) {
	var (
		card    int64
		execErr error
	)
	store.ReadKey(string(args[0]), func(entry storage.Entry, exists bool) {
		if !exists {
			return
		}
		if entry.Type != storage.TypeSet {
			execErr = wrongTypeErr("SCARD")
			return
		}
		card = int64(entry.Set.Len())
	})
	if execErr != nil {
		return Result{}, execErr
	}
	return Integer(card), nil
}

func handleSUnion(store storage.Store, args [][]byte) (Result, error) {
	keys := argsToKeys(args)
	var (
		items   []Result
		execErr error
	)
	store.ReadKeys(keys, func(results []storage.GetResult) {
		seen := make(map[string]struct{})
		for _, r := range results {
			if !r.Found {
				continue
			}
			if r.Entry.Type != storage.TypeSet {
				execErr = wrongTypeErr("SUNION")
				return
			}
			for _, m := range r.Entry.Set.Members() {
				seen[m] = struct{}{}
			}
		}
		items = setMapToResults(seen)
	})
	if execErr != nil {
		return Result{}, execErr
	}
	return ArrayResult(items), nil
}

func handleSInter(store storage.Store, args [][]byte) (Result, error) {
	keys := argsToKeys(args)
	var (
		items   []Result
		execErr error
	)
	store.ReadKeys(keys, func(results []storage.GetResult) {
		for _, r := range results {
			if r.Found && r.Entry.Type != storage.TypeSet {
				execErr = wrongTypeErr("SINTER")
				return
			}
		}
		for _, r := range results {
			if !r.Found {
				items = []Result{}
				return
			}
		}

		// Pick the smallest set to minimize membership probes.
		smallest := results[0].Entry.Set
		for _, r := range results[1:] {
			if r.Entry.Set.Len() < smallest.Len() {
				smallest = r.Entry.Set
			}
		}

		items = make([]Result, 0, smallest.Len())
		for _, m := range smallest.Members() {
			inAll := true
			for _, r := range results {
				if r.Entry.Set == smallest {
					continue
				}
				if !r.Entry.Set.Contains(m) {
					inAll = false
					break
				}
			}
			if inAll {
				items = append(items, BulkString([]byte(m)))
			}
		}
	})
	if execErr != nil {
		return Result{}, execErr
	}
	return ArrayResult(items), nil
}

func handleSDiff(store storage.Store, args [][]byte) (Result, error) {
	keys := argsToKeys(args)
	var (
		items   []Result
		execErr error
	)
	store.ReadKeys(keys, func(results []storage.GetResult) {
		for _, r := range results {
			if r.Found && r.Entry.Type != storage.TypeSet {
				execErr = wrongTypeErr("SDIFF")
				return
			}
		}
		if !results[0].Found {
			items = []Result{}
			return
		}

		items = make([]Result, 0, results[0].Entry.Set.Len())
		for _, m := range results[0].Entry.Set.Members() {
			excluded := false
			for _, other := range results[1:] {
				if other.Found && other.Entry.Set.Contains(m) {
					excluded = true
					break
				}
			}
			if !excluded {
				items = append(items, BulkString([]byte(m)))
			}
		}
	})
	if execErr != nil {
		return Result{}, execErr
	}
	return ArrayResult(items), nil
}

func setMapToResults(m map[string]struct{}) []Result {
	out := make([]Result, 0, len(m))
	for k := range m {
		out = append(out, BulkString([]byte(k)))
	}
	return out
}
