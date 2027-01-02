package auth

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func newTest(t *testing.T) (*Auth, *time.Time) {
	t.Helper()
	now := time.Date(2025, 1, 1, 12, 0, 0, 0, time.UTC)
	a, err := New(Options{Username: "me", Password: "secret", Token: "tok123"})
	if err != nil {
		t.Fatal(err)
	}
	a.now = func() time.Time { return now }
	return a, &now
}

func TestLoginSetsCookieAndAuthenticate(t *testing.T) {
	a, _ := newTest(t)
	if _, err := a.Login("1.1.1.1", "me", "wrong"); !errors.Is(err, ErrCredentials) {
		t.Fatalf("wrong password: got %v", err)
	}
	sess, err := a.Login("1.1.1.1", "me", "secret")
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "/api/items", nil)
	r.AddCookie(&http.Cookie{Name: CookieName, Value: sess})
	if via := a.Authenticate(r); via != "cookie" {
		t.Fatalf("cookie auth = %q", via)
	}
	r = httptest.NewRequest("GET", "/api/items", nil)
	r.Header.Set("Authorization", "Bearer tok123")
	if via := a.Authenticate(r); via != "token" {
		t.Fatalf("bearer auth = %q", via)
	}
	r.Header.Set("Authorization", "Bearer nope")
	if via := a.Authenticate(r); via != "" {
		t.Fatalf("bad token should not authenticate, got %q", via)
	}
	r = httptest.NewRequest("GET", "/api/items", nil)
	r.AddCookie(&http.Cookie{Name: CookieName, Value: "forged"})
	if via := a.Authenticate(r); via != "" {
		t.Fatalf("forged cookie should not authenticate, got %q", via)
	}
}

func TestLogoutAndExpiry(t *testing.T) {
	a, now := newTest(t)
	sess, _ := a.Login("1.1.1.1", "me", "secret")
	r := httptest.NewRequest("GET", "/", nil)
	r.AddCookie(&http.Cookie{Name: CookieName, Value: sess})
	if a.Authenticate(r) != "cookie" {
		t.Fatal("should be logged in")
	}
	// 过了 20 天访问一次 → 滑动续期；再过 20 天仍有效
	*now = now.Add(20 * 24 * time.Hour)
	if a.Authenticate(r) != "cookie" {
		t.Fatal("sliding window should keep the session")
	}
	*now = now.Add(20 * 24 * time.Hour)
	if a.Authenticate(r) != "cookie" {
		t.Fatal("session should still be valid after renewal")
	}
	a.Logout(sess)
	if a.Authenticate(r) != "" {
		t.Fatal("logout should kill the session")
	}
	sess, _ = a.Login("1.1.1.1", "me", "secret")
	r = httptest.NewRequest("GET", "/", nil)
	r.AddCookie(&http.Cookie{Name: CookieName, Value: sess})
	*now = now.Add(31 * 24 * time.Hour)
	if a.Authenticate(r) != "" {
		t.Fatal("idle session should expire after TTL")
	}
}

func TestLoginRateLimit(t *testing.T) {
	a, now := newTest(t)
	var err error
	for i := 0; i < failLimit; i++ {
		_, err = a.Login("9.9.9.9", "me", "wrong")
	}
	var lo *LockedOutError
	if !errors.As(err, &lo) || !errors.Is(err, ErrLockedOut) {
		t.Fatalf("after %d failures want lockout, got %v", failLimit, err)
	}
	// 锁定期间即使密码对也拒绝
	if _, err = a.Login("9.9.9.9", "me", "secret"); !errors.Is(err, ErrLockedOut) {
		t.Fatalf("locked ip should be rejected, got %v", err)
	}
	// 别的 IP 不受影响
	if _, err = a.Login("8.8.8.8", "me", "secret"); err != nil {
		t.Fatalf("other ip should still log in: %v", err)
	}
	// 窗口过后恢复
	*now = now.Add(failWindow + time.Second)
	if _, err = a.Login("9.9.9.9", "me", "secret"); err != nil {
		t.Fatalf("after window should log in: %v", err)
	}
}

func TestBearerTokenParsing(t *testing.T) {
	r := httptest.NewRequest("GET", "/", nil)
	if BearerToken(r) != "" {
		t.Fatal("no header → empty")
	}
	r.Header.Set("Authorization", "Basic abc")
	if BearerToken(r) != "" {
		t.Fatal("non-bearer → empty")
	}
	r.Header.Set("Authorization", "BEARER  x y ")
	if got := BearerToken(r); got != "x y" {
		t.Fatalf("case-insensitive scheme + trimmed: got %q", got)
	}
}

func TestNewTokenIsRandom(t *testing.T) {
	a, err := NewToken()
	if err != nil || len(a) != 43 {
		t.Fatalf("token %q err %v", a, err)
	}
	b, _ := NewToken()
	if a == b {
		t.Fatal("tokens should differ")
	}
}

func TestSetTokenHotSwap(t *testing.T) {
	a, _ := newTest(t)
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set("Authorization", "Bearer tok123")
	if a.Authenticate(r) != "token" {
		t.Fatal("old token should work")
	}
	a.SetToken("new-token")
	if a.Authenticate(r) != "" {
		t.Fatal("old token must stop working after rotate")
	}
	r.Header.Set("Authorization", "Bearer new-token")
	if a.Authenticate(r) != "token" {
		t.Fatal("new token should work")
	}
}
