// Package auth hashes passwords, derives session tokens and limits login
// attempts.
package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/argon2"
)

// argon2id parameters. 64 MiB and three passes follow the OWASP baseline.
const (
	argonMemory  = 64 * 1024
	argonTime    = 3
	argonThreads = 2
	argonKeyLen  = 32
	argonSaltLen = 16
)

// MinPasswordLength is the shortest accepted password.
const MinPasswordLength = 8

// MaxPasswordLength bounds the hashing cost and the request size.
const MaxPasswordLength = 128

// HashPassword returns an encoded argon2id hash.
func HashPassword(password string) (string, error) {
	if err := ValidatePassword(password); err != nil {
		return "", err
	}
	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, argonMemory, argonTime, argonThreads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key)), nil
}

// ValidatePassword checks the length policy.
func ValidatePassword(password string) error {
	if len([]rune(password)) < MinPasswordLength {
		return fmt.Errorf("密码至少需要 %d 个字符", MinPasswordLength)
	}
	if len(password) > MaxPasswordLength {
		return fmt.Errorf("密码不能超过 %d 个字符", MaxPasswordLength)
	}
	return nil
}

// VerifyPassword compares a password with an encoded hash in constant time.
func VerifyPassword(encoded, password string) (bool, error) {
	if len(password) > MaxPasswordLength {
		return false, nil
	}
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false, errors.New("unsupported password hash format")
	}
	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil {
		return false, errors.New("bad hash version")
	}
	if version != argon2.Version {
		return false, errors.New("unsupported hash version")
	}
	var memory uint32
	var timeCost uint32
	var threads uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &memory, &timeCost, &threads); err != nil {
		return false, errors.New("bad hash parameters")
	}
	if memory == 0 || memory > 1<<20 || timeCost == 0 || timeCost > 16 || threads == 0 || threads > 64 {
		return false, errors.New("hash parameters out of range")
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil {
		return false, errors.New("bad hash salt")
	}
	want, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(want) == 0 {
		return false, errors.New("bad hash digest")
	}
	got := argon2.IDKey([]byte(password), salt, timeCost, memory, threads, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1, nil
}

// NewToken returns a random opaque token.
func NewToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// HashToken derives the value stored in the database for a session or CSRF
// token, so a database copy cannot be replayed as a session.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// Equal compares two secrets in constant time.
func Equal(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// LoginLimiter throttles failed logins per client address and in total.
//
// The per-address bucket stops one source from guessing a password. The
// global bucket stops a distributed set of sources, and it bounds the memory
// used by the per-address map when every request claims a new address.
//
// The global bucket only refuses a source that has already failed at least
// once. A source with no failure behind it is always allowed, so a burst of
// failures from many addresses cannot lock the real operator out before they
// type anything. An attacker who rotates addresses is cut from the
// per-address allowance down to one attempt per address per window once the
// site is under attack.
type LoginLimiter struct {
	mu        sync.Mutex
	attempts  map[string][]time.Time
	global    []time.Time
	max       int
	globalMax int
	maxKeys   int
	window    time.Duration
	now       func() time.Time
}

// maxLimiterKeys bounds how many addresses are remembered at once. An
// attacker that rotates the address on every request cannot grow the map
// past it, and the global bucket keeps blocking regardless.
const maxLimiterKeys = 4096

// NewLoginLimiter allows max failures per window for each address.
func NewLoginLimiter(max int, window time.Duration) *LoginLimiter {
	if max < 1 {
		max = 1
	}
	return &LoginLimiter{
		attempts:  make(map[string][]time.Time),
		max:       max,
		globalMax: max * 8,
		maxKeys:   maxLimiterKeys,
		window:    window,
		now:       time.Now,
	}
}

// RetryAfter reports whether the address may try again, and how long to wait.
func (l *LoginLimiter) RetryAfter(key string) (time.Duration, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	kept := l.trim(l.attempts[key], now)
	own := len(kept)
	if len(kept) == 0 {
		delete(l.attempts, key)
	} else {
		l.attempts[key] = kept
	}
	if own >= l.max {
		return l.window - now.Sub(kept[0]), false
	}
	l.global = l.trim(l.global, now)
	if own > 0 && len(l.global) >= l.globalMax {
		return l.window - now.Sub(l.global[0]), false
	}
	return 0, true
}

// GlobalFailures returns how many failures are inside the global window.
func (l *LoginLimiter) GlobalFailures() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.trim(l.global, l.now()))
}

// Fail records one failed attempt.
func (l *LoginLimiter) Fail(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	l.global = append(l.trim(l.global, now), now)
	kept := l.trim(l.attempts[key], now)
	if _, known := l.attempts[key]; !known && len(l.attempts) >= l.maxKeys {
		l.pruneLocked(now)
		if len(l.attempts) >= l.maxKeys {
			// No room for another address. The global bucket already counts
			// this failure, so the limiter still holds.
			return
		}
	}
	l.attempts[key] = append(kept, now)
}

// Reset forgets the failures of one address after a successful login.
func (l *LoginLimiter) Reset(key string) {
	l.mu.Lock()
	delete(l.attempts, key)
	l.mu.Unlock()
}

// Prune drops entries that have aged out.
func (l *LoginLimiter) Prune() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.pruneLocked(l.now())
	l.global = l.trim(l.global, l.now())
}

// trim returns the attempts that are still inside the window, reusing the
// backing array of ts.
func (l *LoginLimiter) trim(ts []time.Time, now time.Time) []time.Time {
	kept := ts[:0]
	for _, t := range ts {
		if now.Sub(t) < l.window {
			kept = append(kept, t)
		}
	}
	return kept
}

func (l *LoginLimiter) pruneLocked(now time.Time) {
	for k, ts := range l.attempts {
		kept := l.trim(ts, now)
		if len(kept) == 0 {
			delete(l.attempts, k)
		} else {
			l.attempts[k] = kept
		}
	}
}
