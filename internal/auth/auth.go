// Package auth 单用户认证，没有用户系统：
//
//   - 浏览器：用户名 + 密码（来自环境变量）换一个 HttpOnly Cookie 会话，保存在内存里。
//   - 程序 / AI / MCP：长期 Bearer token（启动时生成并保存在 data/config.json，或 WORDBOX_TOKEN 指定）。
//
// 登录失败按 IP 限速，拖慢暴力猜解。
package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// CookieName 会话 Cookie 的名字。
const CookieName = "wordbox_session"

const (
	sessionTTL = 30 * 24 * time.Hour // 滑动过期：30 天没访问就要重新登录
	failLimit  = 20                  // 同一 IP 在窗口内最多失败这么多次
	failWindow = 15 * time.Minute
	sweepAt    = 1024 // 会话 / 失败记录超过这个数时顺手清理过期的
)

// Options 创建 Auth 的参数。
type Options struct {
	Username string
	Password string
	Token    string // 为空则自动生成一个
}

// ErrCredentials 用户名或密码不对。
var ErrCredentials = errors.New("用户名或密码错误")

// ErrLockedOut 登录失败次数过多；具体原因见 LockedOutError。
var ErrLockedOut = errors.New("登录失败次数过多，稍后再试")

type Auth struct {
	name     string
	username [32]byte // 存摘要，便于恒定时间比较
	password [32]byte
	token    [32]byte
	ttl      time.Duration
	now      func() time.Time

	mu       sync.Mutex
	sessions map[string]time.Time
	failures map[string]*failure
}

type failure struct {
	count int
	since time.Time
}

// New 创建 Auth；Username 为空时用 admin，Password / Token 为空会返回错误（调用方应先给出清晰提示）。
func New(o Options) (*Auth, error) {
	if o.Username == "" {
		o.Username = "admin"
	}
	if o.Password == "" {
		return nil, errors.New("密码为空")
	}
	if o.Token == "" {
		return nil, errors.New("token 为空")
	}
	return &Auth{
		name:     o.Username,
		username: digest(o.Username),
		password: digest(o.Password),
		token:    digest(o.Token),
		ttl:      sessionTTL,
		now:      time.Now,
		sessions: map[string]time.Time{},
		failures: map[string]*failure{},
	}, nil
}

// LockedOutError 登录被限速。
type LockedOutError struct{ RetryAfter time.Duration }

func (e *LockedOutError) Error() string {
	mins := int(e.RetryAfter.Round(time.Minute).Minutes())
	if mins < 1 {
		mins = 1
	}
	return ErrLockedOut.Error() + "（约 " + strconv.Itoa(mins) + " 分钟后可重试）"
}

func (e *LockedOutError) Unwrap() error { return ErrLockedOut }

// Username 登录用的用户名。
func (a *Auth) Username() string { return a.name }

// NewToken 生成一个随机 token（32 字节，base64url，43 个字符）。
func NewToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func digest(s string) [32]byte { return sha256.Sum256([]byte(s)) }

func randomID() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// Login 校验用户名密码；成功返回新的会话 ID。
// 失败计入该 IP 的失败次数，超过上限后返回 *LockedOutError。
func (a *Auth) Login(ip, username, password string) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if retry, locked := a.lockedLocked(ip); locked {
		return "", &LockedOutError{RetryAfter: retry}
	}
	u, pw := digest(username), digest(password)
	uOK := subtle.ConstantTimeCompare(a.username[:], u[:]) == 1
	pOK := subtle.ConstantTimeCompare(a.password[:], pw[:]) == 1
	if !(uOK && pOK) {
		a.recordFailureLocked(ip)
		if retry, locked := a.lockedLocked(ip); locked {
			return "", &LockedOutError{RetryAfter: retry}
		}
		return "", ErrCredentials
	}
	delete(a.failures, ip)
	a.sweepLocked()
	id, err := randomID()
	if err != nil {
		return "", err
	}
	a.sessions[id] = a.now().Add(a.ttl)
	return id, nil
}

func (a *Auth) lockedLocked(ip string) (time.Duration, bool) {
	f := a.failures[ip]
	if f == nil {
		return 0, false
	}
	if a.now().Sub(f.since) > failWindow {
		delete(a.failures, ip)
		return 0, false
	}
	if f.count < failLimit {
		return 0, false
	}
	return f.since.Add(failWindow).Sub(a.now()), true
}

func (a *Auth) recordFailureLocked(ip string) {
	f := a.failures[ip]
	if f == nil || a.now().Sub(f.since) > failWindow {
		f = &failure{since: a.now()}
		a.failures[ip] = f
	}
	f.count++
}

// Logout 让会话失效。
func (a *Auth) Logout(session string) {
	if session == "" {
		return
	}
	a.mu.Lock()
	delete(a.sessions, session)
	a.mu.Unlock()
}

// SetToken 替换 API token（wordbox token --rotate 后由服务热加载，旧 token 立即失效）。
func (a *Auth) SetToken(t string) {
	a.mu.Lock()
	a.token = digest(t)
	a.mu.Unlock()
}

// Authenticate 判断请求是否已登录；返回认证方式："cookie" 或 "token"，未认证返回 ""。
func (a *Auth) Authenticate(r *http.Request) string {
	if tok := BearerToken(r); tok != "" {
		d := digest(tok)
		a.mu.Lock()
		ok := subtle.ConstantTimeCompare(a.token[:], d[:]) == 1
		a.mu.Unlock()
		if ok {
			return "token"
		}
		return ""
	}
	c, err := r.Cookie(CookieName)
	if err != nil || c.Value == "" {
		return ""
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	exp, ok := a.sessions[c.Value]
	if !ok {
		return ""
	}
	if a.now().After(exp) {
		delete(a.sessions, c.Value)
		return ""
	}
	a.sessions[c.Value] = a.now().Add(a.ttl) // 滑动续期
	a.sweepLocked()
	return "cookie"
}

// BearerToken 取出 Authorization: Bearer xxx 里的 token。
func BearerToken(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if len(h) <= 7 || !strings.EqualFold(h[:7], "bearer ") {
		return ""
	}
	return strings.TrimSpace(h[7:])
}

func (a *Auth) sweepLocked() {
	if len(a.sessions) < sweepAt && len(a.failures) < sweepAt {
		return
	}
	now := a.now()
	for k, exp := range a.sessions {
		if now.After(exp) {
			delete(a.sessions, k)
		}
	}
	for k, f := range a.failures {
		if now.Sub(f.since) > failWindow {
			delete(a.failures, k)
		}
	}
}

// SetSessionCookie 把会话 ID 写进 Cookie。
func (a *Auth) SetSessionCookie(w http.ResponseWriter, r *http.Request, session string) {
	http.SetCookie(w, &http.Cookie{
		Name:     CookieName,
		Value:    session,
		Path:     "/",
		MaxAge:   int(a.ttl / time.Second),
		HttpOnly: true,
		Secure:   isHTTPS(r),
		SameSite: http.SameSiteLaxMode,
	})
}

// ClearSessionCookie 让浏览器删掉 Cookie。
func (a *Auth) ClearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name: CookieName, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: isHTTPS(r), SameSite: http.SameSiteLaxMode,
	})
}

// isHTTPS 请求是否走的是 HTTPS（含反代终止 TLS 后透传的 X-Forwarded-Proto）。
func isHTTPS(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

// ClientIP 取请求方 IP（取不到返回原始地址）。
func ClientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
