package auth

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestHashAndVerify(t *testing.T) {
	hash, err := HashPassword("correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(hash, "correct horse battery") {
		t.Fatal("hash leaked the password")
	}
	ok, err := VerifyPassword(hash, "correct horse battery")
	if err != nil || !ok {
		t.Fatalf("verify failed: ok=%v err=%v", ok, err)
	}
	ok, err = VerifyPassword(hash, "wrong password!!")
	if err != nil || ok {
		t.Fatalf("wrong password accepted: ok=%v err=%v", ok, err)
	}
	if _, err := HashPassword("short"); err == nil {
		t.Fatal("short password accepted")
	}
	if _, err := VerifyPassword("garbage", "x"); err == nil {
		t.Fatal("garbage hash accepted")
	}
}

func TestTokenAndHash(t *testing.T) {
	a, err := NewToken()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := NewToken()
	if a == b || len(a) < 40 {
		t.Fatalf("tokens must be random and long: %q %q", a, b)
	}
	if HashToken(a) == a {
		t.Fatal("token hash must not equal the token")
	}
	if !Equal(HashToken(a), HashToken(a)) || Equal(HashToken(a), HashToken(b)) {
		t.Fatal("token hashing is not stable")
	}
}

func TestLoginLimiter(t *testing.T) {
	l := NewLoginLimiter(3, time.Minute)
	if _, ok := l.RetryAfter("1.2.3.4"); !ok {
		t.Fatal("fresh key should be allowed")
	}
	l.Fail("1.2.3.4")
	l.Fail("1.2.3.4")
	if _, ok := l.RetryAfter("1.2.3.4"); !ok {
		t.Fatal("two failures should still be allowed")
	}
	l.Fail("1.2.3.4")
	if wait, ok := l.RetryAfter("1.2.3.4"); ok || wait <= 0 {
		t.Fatalf("third failure should block, wait=%v ok=%v", wait, ok)
	}
	if _, ok := l.RetryAfter("5.6.7.8"); !ok {
		t.Fatal("other keys must not be blocked")
	}
	l.Reset("1.2.3.4")
	if _, ok := l.RetryAfter("1.2.3.4"); !ok {
		t.Fatal("reset should clear failures")
	}
}

func TestLoginLimiterGlobalCap(t *testing.T) {
	// Each address may fail three times, but the total is capped, so a set of
	// addresses cannot keep guessing.
	l := NewLoginLimiter(3, time.Minute)
	blocked := 0
	for i := 0; i < 40; i++ {
		key := fmt.Sprintf("10.0.0.%d", i)
		for j := 0; j < 3; j++ {
			l.Fail(key)
		}
		if _, ok := l.RetryAfter(key); !ok {
			blocked++
		}
	}
	if blocked == 0 {
		t.Fatal("the global cap never blocked anything")
	}
	// A source that has never failed is still allowed: a distributed burst
	// must not lock the real operator out before they type anything.
	if _, ok := l.RetryAfter("203.0.113.1"); !ok {
		t.Fatal("a source that has not failed must not be refused")
	}
	// One failure is enough for the global cap to apply to that source, so a
	// distributed attacker gets one attempt per address and window instead of
	// the full per-address allowance.
	l.Fail("203.0.113.2")
	if _, ok := l.RetryAfter("203.0.113.2"); ok {
		t.Fatal("a source with a failure must be refused while the global bucket is full")
	}
}

func TestLoginLimiterMapIsBounded(t *testing.T) {
	l := NewLoginLimiter(5, time.Minute)
	for i := 0; i < maxLimiterKeys*3; i++ {
		l.Fail(fmt.Sprintf("10.%d.%d.%d", i>>16&255, i>>8&255, i&255))
	}
	l.mu.Lock()
	n := len(l.attempts)
	l.mu.Unlock()
	if n > maxLimiterKeys {
		t.Fatalf("attempt map grew to %d entries, cap is %d", n, maxLimiterKeys)
	}
}
