package engine

import (
	"time"

	"cachex/internal/storage"
)

func expireCommands() []Command {
	return []Command{
		{Name: "EXPIRE", Summary: "Sets a key's time to live in seconds.", MinArgs: 2, MaxArgs: 2, Handler: handleExpire},
		{Name: "PEXPIRE", Summary: "Sets a key's time to live in milliseconds.", MinArgs: 2, MaxArgs: 2, Handler: handlePExpire},
		{Name: "EXPIREAT", Summary: "Sets a key's expiration as a Unix timestamp in seconds.", MinArgs: 2, MaxArgs: 2, Handler: handleExpireAt},
		{Name: "PEXPIREAT", Summary: "Sets a key's expiration as a Unix timestamp in milliseconds.", MinArgs: 2, MaxArgs: 2, Handler: handlePExpireAt},
		{Name: "TTL", Summary: "Returns the remaining time to live of a key in seconds.", MinArgs: 1, MaxArgs: 1, Handler: handleTTL},
		{Name: "PTTL", Summary: "Returns the remaining time to live of a key in milliseconds.", MinArgs: 1, MaxArgs: 1, Handler: handlePTTL},
		{Name: "PERSIST", Summary: "Removes the expiration from a key.", MinArgs: 1, MaxArgs: 1, Handler: handlePersist},
	}
}

func handleExpire(store storage.Store, args [][]byte) (Result, error) {
	secs, ok := parseStrictInt64(args[1])
	if !ok {
		return Result{}, newCommandError(CodeNotInteger, "EXPIRE", "value is not an integer or out of range", ErrNotInteger)
	}
	expiresAt := store.Now().Add(time.Duration(secs) * time.Second)
	if store.SetExpire(string(args[0]), expiresAt) {
		return Integer(1), nil
	}
	return Integer(0), nil
}

func handlePExpire(store storage.Store, args [][]byte) (Result, error) {
	ms, ok := parseStrictInt64(args[1])
	if !ok {
		return Result{}, newCommandError(CodeNotInteger, "PEXPIRE", "value is not an integer or out of range", ErrNotInteger)
	}
	expiresAt := store.Now().Add(time.Duration(ms) * time.Millisecond)
	if store.SetExpire(string(args[0]), expiresAt) {
		return Integer(1), nil
	}
	return Integer(0), nil
}

func handleExpireAt(store storage.Store, args [][]byte) (Result, error) {
	ts, ok := parseStrictInt64(args[1])
	if !ok {
		return Result{}, newCommandError(CodeNotInteger, "EXPIREAT", "value is not an integer or out of range", ErrNotInteger)
	}
	if store.SetExpire(string(args[0]), time.Unix(ts, 0)) {
		return Integer(1), nil
	}
	return Integer(0), nil
}

func handlePExpireAt(store storage.Store, args [][]byte) (Result, error) {
	tsMs, ok := parseStrictInt64(args[1])
	if !ok {
		return Result{}, newCommandError(CodeNotInteger, "PEXPIREAT", "value is not an integer or out of range", ErrNotInteger)
	}
	if store.SetExpire(string(args[0]), time.UnixMilli(tsMs)) {
		return Integer(1), nil
	}
	return Integer(0), nil
}

func handleTTL(store storage.Store, args [][]byte) (Result, error) {
	rem, hasExpiry, exists := store.TTL(string(args[0]))
	if !exists {
		return Integer(-2), nil
	}
	if !hasExpiry {
		return Integer(-1), nil
	}
	secs := int64(rem / time.Second)
	if rem%time.Second >= time.Second/2 {
		secs++
	}
	if secs < 0 {
		secs = 0
	}
	return Integer(secs), nil
}

func handlePTTL(store storage.Store, args [][]byte) (Result, error) {
	rem, hasExpiry, exists := store.TTL(string(args[0]))
	if !exists {
		return Integer(-2), nil
	}
	if !hasExpiry {
		return Integer(-1), nil
	}
	ms := rem.Milliseconds()
	if ms < 0 {
		ms = 0
	}
	return Integer(ms), nil
}

func handlePersist(store storage.Store, args [][]byte) (Result, error) {
	if store.Persist(string(args[0])) {
		return Integer(1), nil
	}
	return Integer(0), nil
}
