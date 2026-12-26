// Package security provides role-based authentication/authorization (AUTH,
// ACL), constant-time credential verification, per-client request and auth rate
// limiting, and TLS configuration helpers using only the Go standard library.
package security

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

const passwordKDFIterations = 100000

// Role identifies a user's authorization level.
type Role string

const (
	RoleAdmin     Role = "admin"
	RoleReadWrite Role = "readwrite"
	RoleReadOnly  Role = "readonly"
)

var (
	// ErrAuthFailed is returned for invalid credentials without revealing
	// whether the username or password was incorrect.
	ErrAuthFailed = errors.New("WRONGPASS invalid username-password pair")
	// ErrAuthRateLimited is returned when too many failed AUTH attempts occur.
	ErrAuthRateLimited = errors.New("ERR too many authentication attempts; try again later")
	// ErrNoPermission is returned when a user's role forbids a command.
	ErrNoPermission = errors.New("NOPERM user has no permissions to run this command")
)

// UserSpec describes a provisioned account prior to hashing its secret.
type UserSpec struct {
	Username string
	Password string
	Role     Role
}

// User represents an authenticated account (stores only salted iterated hash).
type User struct {
	Username string
	Role     Role
	salt     [16]byte
	hash     [sha256.Size]byte
}

func derivePasswordHash(password string, salt [16]byte) [sha256.Size]byte {
	key, err := pbkdf2.Key(sha256.New, password, salt[:], passwordKDFIterations, sha256.Size)
	if err != nil {
		panic("security.derivePasswordHash: " + err.Error())
	}
	var sum [sha256.Size]byte
	copy(sum[:], key)
	return sum
}

// AuthManager validates credentials in constant time, enforces AUTH attempt
// rate limits, and checks role permissions.
type AuthManager struct {
	mu           sync.Mutex
	users        map[string]*User
	maxAttempts  int
	window       time.Duration
	attempts     map[string][]time.Time
	nowFn        func() time.Time
	authFailures int64
}

// NewAuthManager constructs an AuthManager from provisioned UserSpecs.
// Plaintext passwords are hashed immediately with SHA-256 and discarded.
func NewAuthManager(specs []UserSpec, maxAttempts int, window time.Duration) *AuthManager {
	if maxAttempts <= 0 {
		maxAttempts = 5
	}
	if window <= 0 {
		window = time.Minute
	}
	users := make(map[string]*User, len(specs))
	for _, s := range specs {
		name := strings.TrimSpace(s.Username)
		if name == "" || s.Password == "" {
			continue
		}
		var salt [16]byte
		if _, err := rand.Read(salt[:]); err != nil {
			panic("security.NewAuthManager: crypto/rand failed: " + err.Error())
		}
		users[name] = &User{
			Username: name,
			Role:     s.Role,
			salt:     salt,
			hash:     derivePasswordHash(s.Password, salt),
		}
	}
	return &AuthManager{
		users:       users,
		maxAttempts: maxAttempts,
		window:      window,
		attempts:    make(map[string][]time.Time),
		nowFn:       time.Now,
	}
}

// Enabled reports whether authentication is configured with at least one user.
func (a *AuthManager) Enabled() bool {
	if a == nil {
		return false
	}
	return len(a.users) > 0
}

// Failures returns the total number of failed authentication attempts.
func (a *AuthManager) Failures() int64 {
	if a == nil {
		return 0
	}
	a.mu.Lock()
	n := a.authFailures
	a.mu.Unlock()
	return n
}

// Authenticate verifies username and password in constant time while enforcing
// per-client failed-attempt rate limiting.
func (a *AuthManager) Authenticate(clientKey, username, password string) (*User, error) {
	if !a.Enabled() {
		return &User{Username: "default", Role: RoleAdmin}, nil
	}

	now := a.nowFn()
	a.mu.Lock()
	recent := pruneWindow(a.attempts[clientKey], now.Add(-a.window))
	if len(recent) >= a.maxAttempts {
		a.attempts[clientKey] = recent
		a.authFailures++
		a.mu.Unlock()
		return nil, ErrAuthRateLimited
	}
	a.mu.Unlock()

	u, exists := a.users[username]
	// Always perform KDF + constant-time comparison even when the user does not
	// exist to avoid timing leaks on username enumeration.
	var salt [16]byte
	var dummy [sha256.Size]byte
	target := dummy[:]
	if exists {
		salt = u.salt
		target = u.hash[:]
	}
	provided := derivePasswordHash(password, salt)
	match := subtle.ConstantTimeCompare(provided[:], target) == 1 && exists
	if !match {
		a.mu.Lock()
		recent = pruneWindow(a.attempts[clientKey], now.Add(-a.window))
		a.attempts[clientKey] = append(recent, now)
		a.authFailures++
		a.mu.Unlock()
		return nil, ErrAuthFailed
	}

	a.mu.Lock()
	delete(a.attempts, clientKey)
	a.mu.Unlock()
	return &User{Username: u.Username, Role: u.Role}, nil
}

// ClearClient removes tracked auth-attempt history for clientKey on disconnect
// (keeping bounded memory while still preserving recent failures? Wait: we keep
// failed attempts keyed by remote IP so reconnecting cannot bypass rate limit).
func (a *AuthManager) PruneExpired() {
	if a == nil {
		return
	}
	cutoff := a.nowFn().Add(-a.window)
	a.mu.Lock()
	for k, ts := range a.attempts {
		kept := pruneWindow(ts, cutoff)
		if len(kept) == 0 {
			delete(a.attempts, k)
		} else {
			a.attempts[k] = kept
		}
	}
	a.mu.Unlock()
}

// ACLList returns safe, redacted ACL entries without passwords or hashes.
func (a *AuthManager) ACLList() []string {
	if !a.Enabled() {
		return []string{"user default on nopass role:admin"}
	}
	names := make([]string, 0, len(a.users))
	for name := range a.users {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]string, len(names))
	for i, name := range names {
		u := a.users[name]
		out[i] = fmt.Sprintf("user %s on role:%s", u.Username, u.Role)
	}
	return out
}

// CheckPermission verifies whether role is authorized to execute cmd.
func CheckPermission(role Role, cmd string) error {
	upper := strings.ToUpper(strings.TrimSpace(cmd))
	switch upper {
	case "AUTH", "ACL", "PING", "ECHO", "QUIT":
		return nil
	}

	if role == RoleAdmin {
		return nil
	}

	// Admin-only commands.
	switch upper {
	case "FLUSHDB", "SAVE", "BGSAVE", "REPLICAOF", "REPLSYNC":
		return fmt.Errorf("%w: %s", ErrNoPermission, strings.ToLower(upper))
	}

	if role == RoleReadWrite {
		return nil
	}

	// Read-only role allowlist.
	switch upper {
	case "GET", "MGET", "EXISTS", "TYPE", "DBSIZE",
		"LRANGE", "LLEN", "LINDEX",
		"HGET", "HEXISTS", "HGETALL", "HLEN", "HKEYS", "HVALS",
		"SISMEMBER", "SMEMBERS", "SCARD", "SUNION", "SINTER", "SDIFF",
		"ZSCORE", "ZCARD", "ZRANK", "ZREVRANK", "ZRANGE", "ZREVRANGE",
		"TTL", "PTTL", "LASTSAVE", "INFO", "ROLE",
		"SUBSCRIBE", "UNSUBSCRIBE", "PSUBSCRIBE", "PUNSUBSCRIBE", "PUBSUB",
		"WATCH", "UNWATCH", "MULTI", "DISCARD", "EXEC":
		return nil
	default:
		return fmt.Errorf("%w: %s", ErrNoPermission, strings.ToLower(upper))
	}
}

func pruneWindow(ts []time.Time, cutoff time.Time) []time.Time {
	keep := 0
	for _, t := range ts {
		if t.After(cutoff) {
			ts[keep] = t
			keep++
		}
	}
	return ts[:keep]
}
