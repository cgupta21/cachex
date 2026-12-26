package engine

import (
	"errors"
	"math"
	"strconv"
	"strings"
	"time"

	"cachex/internal/eviction"
	"cachex/internal/storage"
)

func registerCoreCommands(reg *Registry) {
	core := []Command{
		{
			Name:    "PING",
			Summary: "Returns PONG or echoes the provided message.",
			MinArgs: 0,
			MaxArgs: 1,
			Handler: handlePing,
		},
		{
			Name:    "ECHO",
			Summary: "Echoes the given binary-safe argument.",
			MinArgs: 1,
			MaxArgs: 1,
			Handler: handleEcho,
		},
		{
			Name:    "SET",
			Summary: "Sets key to hold the binary-safe string value with optional EX, PX, NX, XX, or KEEPTTL.",
			MinArgs: 2,
			MaxArgs: -1,
			Handler: handleSet,
		},
		{
			Name:    "GET",
			Summary: "Gets the value of key, or null if the key does not exist.",
			MinArgs: 1,
			MaxArgs: 1,
			Handler: handleGet,
		},
		{
			Name:    "DEL",
			Summary: "Removes the specified keys and returns the count removed.",
			MinArgs: 1,
			MaxArgs: -1,
			Handler: handleDel,
		},
		{
			Name:    "EXISTS",
			Summary: "Returns the count of existing keys among the arguments.",
			MinArgs: 1,
			MaxArgs: -1,
			Handler: handleExists,
		},
		{
			Name:    "TYPE",
			Summary: "Returns the string representation of the type stored at key.",
			MinArgs: 1,
			MaxArgs: 1,
			Handler: handleType,
		},
		{
			Name:    "MSET",
			Summary: "Atomically sets multiple key-value pairs.",
			MinArgs: 2,
			MaxArgs: -1,
			Handler: handleMSet,
		},
		{
			Name:    "MGET",
			Summary: "Returns the values of all specified keys atomically.",
			MinArgs: 1,
			MaxArgs: -1,
			Handler: handleMGet,
		},
		{
			Name:    "INCR",
			Summary: "Atomically increments the signed 64-bit integer value of key by one.",
			MinArgs: 1,
			MaxArgs: 1,
			Handler: handleIncr,
		},
		{
			Name:    "DECR",
			Summary: "Atomically decrements the signed 64-bit integer value of key by one.",
			MinArgs: 1,
			MaxArgs: 1,
			Handler: handleDecr,
		},
		{
			Name:    "DBSIZE",
			Summary: "Returns the number of keys currently in the database.",
			MinArgs: 0,
			MaxArgs: 0,
			Handler: handleDBSize,
		},
		{
			Name:    "FLUSHDB",
			Summary: "Removes all keys from the database.",
			MinArgs: 0,
			MaxArgs: 0,
			Handler: handleFlushDB,
		},
	}

	core = append(core, listCommands()...)
	core = append(core, hashCommands()...)
	core = append(core, setCommands()...)
	core = append(core, zsetCommands()...)
	core = append(core, expireCommands()...)

	for _, cmd := range core {
		if err := reg.Register(cmd); err != nil {
			panic(err)
		}
	}
}

func handlePing(_ storage.Store, args [][]byte) (Result, error) {
	if len(args) == 0 {
		return SimpleString("PONG"), nil
	}
	return BulkString(args[0]), nil
}

func handleEcho(_ storage.Store, args [][]byte) (Result, error) {
	return BulkString(args[0]), nil
}

func handleSet(store storage.Store, args [][]byte) (Result, error) {
	var opts storage.SetOptions
	hasTTLOpt := false
	hasCondOpt := false

	for i := 2; i < len(args); i++ {
		flag := strings.ToUpper(string(args[i]))
		switch flag {
		case "EX":
			if hasTTLOpt {
				return Result{}, newCommandError(CodeInvalidArgument, "SET", "syntax error", ErrInvalidArgument)
			}
			if i+1 >= len(args) {
				return Result{}, newCommandError(CodeInvalidArgument, "SET", "syntax error", ErrInvalidArgument)
			}
			i++
			secs, ok := parseStrictInt64(args[i])
			if !ok || secs <= 0 {
				return Result{}, newCommandError(CodeInvalidArgument, "SET", "invalid expire time in 'set' command", ErrInvalidArgument)
			}
			opts.HasExpiry = true
			opts.ExpiresAt = store.Now().Add(time.Duration(secs) * time.Second)
			hasTTLOpt = true

		case "PX":
			if hasTTLOpt {
				return Result{}, newCommandError(CodeInvalidArgument, "SET", "syntax error", ErrInvalidArgument)
			}
			if i+1 >= len(args) {
				return Result{}, newCommandError(CodeInvalidArgument, "SET", "syntax error", ErrInvalidArgument)
			}
			i++
			ms, ok := parseStrictInt64(args[i])
			if !ok || ms <= 0 {
				return Result{}, newCommandError(CodeInvalidArgument, "SET", "invalid expire time in 'set' command", ErrInvalidArgument)
			}
			opts.HasExpiry = true
			opts.ExpiresAt = store.Now().Add(time.Duration(ms) * time.Millisecond)
			hasTTLOpt = true

		case "KEEPTTL":
			if hasTTLOpt {
				return Result{}, newCommandError(CodeInvalidArgument, "SET", "syntax error", ErrInvalidArgument)
			}
			opts.KeepTTL = true
			hasTTLOpt = true

		case "NX":
			if hasCondOpt {
				return Result{}, newCommandError(CodeInvalidArgument, "SET", "syntax error", ErrInvalidArgument)
			}
			opts.NX = true
			hasCondOpt = true

		case "XX":
			if hasCondOpt {
				return Result{}, newCommandError(CodeInvalidArgument, "SET", "syntax error", ErrInvalidArgument)
			}
			opts.XX = true
			hasCondOpt = true

		default:
			return Result{}, newCommandError(CodeInvalidArgument, "SET", "syntax error", ErrInvalidArgument)
		}
	}

	applied, err := store.SetWithOptions(string(args[0]), storage.StringEntry(args[1]), opts)
	if err != nil {
		if errors.Is(err, eviction.ErrOOM) {
			return Result{}, newCommandError(CodeOOM, "SET", err.Error(), ErrOOM)
		}
		return Result{}, err
	}
	if !applied {
		return NullResult(), nil
	}
	return OKResult(), nil
}

func handleGet(store storage.Store, args [][]byte) (Result, error) {
	entry, ok := store.Get(string(args[0]))
	if !ok {
		return NullResult(), nil
	}
	if entry.Type != storage.TypeString {
		return Result{}, newCommandError(
			CodeWrongType,
			"GET",
			"operation against a key holding the wrong kind of value",
			ErrWrongType,
		)
	}
	return BulkString(entry.Data), nil
}

func handleDel(store storage.Store, args [][]byte) (Result, error) {
	keys := argsToKeys(args)
	return Integer(store.Delete(keys...)), nil
}

func handleExists(store storage.Store, args [][]byte) (Result, error) {
	keys := argsToKeys(args)
	return Integer(store.Exists(keys...)), nil
}

func handleType(store storage.Store, args [][]byte) (Result, error) {
	return SimpleString(string(store.Type(string(args[0])))), nil
}

func handleMSet(store storage.Store, args [][]byte) (Result, error) {
	if len(args)%2 != 0 {
		return Result{}, newCommandError(
			CodeWrongArity,
			"MSET",
			`wrong number of arguments for "MSET" command`,
			ErrWrongArity,
		)
	}

	items := make([]storage.KeyValue, len(args)/2)
	for i := 0; i < len(args); i += 2 {
		items[i/2] = storage.KeyValue{
			Key:   string(args[i]),
			Value: args[i+1],
		}
	}
	store.SetMany(items)
	return OKResult(), nil
}

func handleMGet(store storage.Store, args [][]byte) (Result, error) {
	keys := argsToKeys(args)
	values := store.GetMany(keys)
	results := make([]Result, len(values))
	for i, val := range values {
		if !val.Found || val.Entry.Type != storage.TypeString {
			results[i] = NullResult()
			continue
		}
		results[i] = BulkString(val.Entry.Data)
	}
	return ArrayResult(results), nil
}

func handleIncr(store storage.Store, args [][]byte) (Result, error) {
	return applyDelta(store, "INCR", string(args[0]), 1)
}

func handleDecr(store storage.Store, args [][]byte) (Result, error) {
	return applyDelta(store, "DECR", string(args[0]), -1)
}

func applyDelta(store storage.Store, cmdName, key string, delta int64) (Result, error) {
	var updated int64
	err := store.Update(key, func(current storage.Entry, exists bool) (storage.Entry, bool, error) {
		var val int64
		if exists {
			if current.Type != storage.TypeString {
				return storage.Entry{}, false, newCommandError(
					CodeWrongType,
					cmdName,
					"operation against a key holding the wrong kind of value",
					ErrWrongType,
				)
			}
			parsed, ok := parseStrictInt64(current.Data)
			if !ok {
				return storage.Entry{}, false, newCommandError(
					CodeNotInteger,
					cmdName,
					"value is not an integer or out of range",
					ErrNotInteger,
				)
			}
			val = parsed
		}

		if (delta > 0 && val > math.MaxInt64-delta) || (delta < 0 && val < math.MinInt64-delta) {
			return storage.Entry{}, false, newCommandError(
				CodeIntegerOverflow,
				cmdName,
				"increment or decrement would overflow",
				ErrIntegerOverflow,
			)
		}

		updated = val + delta
		return storage.StringEntry(strconv.AppendInt(nil, updated, 10)), true, nil
	})
	if err != nil {
		return Result{}, err
	}
	return Integer(updated), nil
}

func handleDBSize(store storage.Store, _ [][]byte) (Result, error) {
	return Integer(store.Size()), nil
}

func handleFlushDB(store storage.Store, _ [][]byte) (Result, error) {
	store.Flush()
	return OKResult(), nil
}

func argsToKeys(args [][]byte) []string {
	keys := make([]string, len(args))
	for i, a := range args {
		keys[i] = string(a)
	}
	return keys
}

// parseStrictInt64 parses a strict base-10 signed 64-bit integer matching
// Redis integer string rules: optional leading '-', digits only, no whitespace
// and no leading '+'.
func parseStrictInt64(b []byte) (int64, bool) {
	if len(b) == 0 {
		return 0, false
	}

	start := 0
	if b[0] == '-' {
		if len(b) == 1 {
			return 0, false
		}
		start = 1
	}

	for i := start; i < len(b); i++ {
		if b[i] < '0' || b[i] > '9' {
			return 0, false
		}
	}

	n, err := strconv.ParseInt(string(b), 10, 64)
	if err != nil {
		return 0, false
	}
	return n, true
}
