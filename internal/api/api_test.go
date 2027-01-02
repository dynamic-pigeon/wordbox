package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"wordbox/internal/ai"
	"wordbox/internal/auth"
	"wordbox/internal/sched"
	"wordbox/internal/store"
)

const testToken = "test-token-0123456789"

type env struct {
	t   *testing.T
	srv *httptest.Server
	st  *store.Store
}

func newEnv(t *testing.T) *env {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "wordbox.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	a, err := auth.New(auth.Options{Username: "admin", Password: "pw", Token: testToken})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(New(st, a, nil, "test"))
	t.Cleanup(ts.Close)
	return &env{t: t, srv: ts, st: st}
}

// call 发请求；useToken=false 时不带任何凭证。
func (e *env) call(method, path string, body any, useToken bool) (int, map[string]json.RawMessage) {
	e.t.Helper()
	var rd io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		rd = bytes.NewReader(raw)
	}
	req, _ := http.NewRequest(method, e.srv.URL+path, rd)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if useToken {
		req.Header.Set("Authorization", "Bearer "+testToken)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	out := map[string]json.RawMessage{}
	_ = json.Unmarshal(raw, &out)
	return res.StatusCode, out
}

var samplePayload = map[string]any{
	"sentences": []any{map[string]any{
		"text":        "Her resignation took everyone by surprise, but insiders say she had been grooming a successor for months.",
		"translation": "她的辞职让所有人都感到意外，但知情人说几个月来她一直在培养继任者。",
		"items": []any{
			map[string]any{"type": "word", "expression": "resignation", "meaning": "n. 辞职"},
			map[string]any{"type": "phrase", "expression": "take sb by surprise", "meaning": "使某人措手不及", "match": "took sb by surprise"},
			map[string]any{"type": "word", "expression": "groom", "meaning": "v. 培养（继任者）", "note": "句中形式：grooming"},
		},
	}},
}

func TestAuthRequired(t *testing.T) {
	e := newEnv(t)
	// 公开：health、login、静态
	if code, _ := e.call("GET", "/api/health", nil, false); code != 200 {
		t.Fatalf("health should be public, got %d", code)
	}
	if code, _ := e.call("POST", "/api/login", map[string]string{"username": "admin", "password": "bad"}, false); code != 401 {
		t.Fatalf("bad login = %d, want 401", code)
	}
	if code, _ := e.call("GET", "/", nil, false); code != 404 {
		t.Fatalf("static without dist = %d, want 404", code)
	}
	// 其余都要登录
	for _, p := range []string{"/api/items", "/api/prefs", "/api/due", "/api/me", "/api/export"} {
		if code, _ := e.call("GET", p, nil, false); code != 401 {
			t.Fatalf("GET %s without credentials = %d, want 401", p, code)
		}
	}
	if code, _ := e.call("POST", "/api/items", samplePayload, false); code != 401 {
		t.Fatalf("POST /api/items without credentials = %d, want 401", code)
	}
	// 错 token
	req, _ := http.NewRequest("GET", e.srv.URL+"/api/items", nil)
	req.Header.Set("Authorization", "Bearer wrong")
	if res, err := http.DefaultClient.Do(req); err != nil || res.StatusCode != 401 {
		t.Fatalf("wrong token: %v %v", res, err)
	}
	// MCP：token 能通过认证（这里没挂 MCP 处理器，所以落到 404）；Cookie 不行见 TestCookieLoginFlowAndCSRFGuard
	if code, _ := e.call("POST", "/mcp", map[string]any{}, true); code != 404 {
		t.Fatalf("POST /mcp with token = %d, want 404 (no handler)", code)
	}
}

func TestCookieLoginFlowAndCSRFGuard(t *testing.T) {
	e := newEnv(t)
	req, _ := http.NewRequest("POST", e.srv.URL+"/api/login", strings.NewReader(`{"username":"admin","password":"pw"}`))
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("login: %v %v", res, err)
	}
	cookies := res.Cookies()
	res.Body.Close()
	if len(cookies) != 1 || cookies[0].Name != auth.CookieName || !cookies[0].HttpOnly {
		t.Fatalf("login should set one HttpOnly session cookie, got %+v", cookies)
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Jar: jar}
	client.Jar.SetCookies(req.URL, cookies)

	// Cookie 可读
	r, _ := client.Get(e.srv.URL + "/api/me")
	var me map[string]any
	_ = json.NewDecoder(r.Body).Decode(&me)
	r.Body.Close()
	if me["username"] != "admin" || me["via"] != "cookie" {
		t.Fatalf("me = %v", me)
	}
	// 带上服务端的学习日：前端所有"今天"都以它为准
	if today, _ := me["today"].(string); len(today) != 10 {
		t.Fatalf("me should carry the server's learning day, got %v", me)
	}
	// 带 Cookie 的写请求必须是 JSON（表单 CSRF 发不出 application/json）
	r, _ = client.Post(e.srv.URL+"/api/items", "application/x-www-form-urlencoded", strings.NewReader("x=1"))
	if r.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("form post with cookie = %d, want 415", r.StatusCode)
	}
	r.Body.Close()
	// MCP 只收 Bearer：登录了（有 Cookie）也不行
	r, _ = client.Post(e.srv.URL+"/mcp", "application/json", strings.NewReader("{}"))
	if r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("mcp with cookie = %d, want 401", r.StatusCode)
	}
	r.Body.Close()
	// Bearer 不受此限制
	if code, _ := e.call("POST", "/api/items/delete", map[string]any{"expressions": []string{"x"}}, true); code != 200 {
		t.Fatalf("bearer delete = %d", code)
	}
	// 登出后 Cookie 失效
	r, _ = client.Post(e.srv.URL+"/api/logout", "application/json", strings.NewReader("{}"))
	r.Body.Close()
	r, _ = client.Get(e.srv.URL + "/api/me")
	if r.StatusCode != 401 {
		t.Fatalf("after logout = %d, want 401", r.StatusCode)
	}
	r.Body.Close()
}

func TestAddStrictAndWarnings(t *testing.T) {
	e := newEnv(t)
	// strict：groom 在句中是 grooming（规则变形能对上），但加一个句里根本没有的 → 400 + warnings
	p := map[string]any{"sentences": []any{map[string]any{
		"text":  "She's as stubborn as a mule.",
		"items": []any{map[string]any{"type": "phrase", "expression": "foot the bill", "meaning": "付账"}},
	}}}
	code, body := e.call("POST", "/api/items?strict=1", p, true)
	if code != 400 {
		t.Fatalf("strict add = %d, want 400", code)
	}
	var warnings []string
	_ = json.Unmarshal(body["warnings"], &warnings)
	if len(warnings) != 1 || !strings.Contains(warnings[0], "foot the bill") {
		t.Fatalf("warnings = %v", warnings)
	}
	if _, has := body["hint"]; !has {
		t.Fatalf("expected hint in %v", body)
	}
	// 宽松模式：写入但带 warnings
	code, body = e.call("POST", "/api/items", p, true)
	if code != 200 {
		t.Fatalf("lenient add = %d", code)
	}
	var res store.AddResult
	_ = json.Unmarshal(body["added"], &res.Added)
	_ = json.Unmarshal(body["warnings"], &res.Warnings)
	if len(res.Added) != 1 || len(res.Warnings) != 1 {
		t.Fatalf("added=%v warnings=%v", res.Added, res.Warnings)
	}
	// 正常写入 + 合并
	code, body = e.call("POST", "/api/items?strict=1", samplePayload, true)
	if code != 200 {
		t.Fatalf("add = %d %s", code, body["error"])
	}
	var r store.AddResult
	raw, _ := json.Marshal(body)
	_ = json.Unmarshal(raw, &r)
	if len(r.Added) != 3 || len(r.Merged) != 0 || len(r.Warnings) != 0 {
		t.Fatalf("added=%v merged=%v warnings=%v", r.Added, r.Merged, r.Warnings)
	}
	code, body = e.call("POST", "/api/items?strict=1", samplePayload, true)
	_ = json.Unmarshal(body["merged"], &r.Merged)
	if code != 200 || len(r.Merged) != 3 {
		t.Fatalf("second add should merge 3: %d %v", code, body["merged"])
	}
	// 空载荷 → 空结果，不报错
	if code, _ := e.call("POST", "/api/items", map[string]any{"sentences": []any{}}, true); code != 200 {
		t.Fatalf("empty payload = %d", code)
	}
}

func TestExpressionOps(t *testing.T) {
	e := newEnv(t)
	if code, body := e.call("POST", "/api/items?strict=1", samplePayload, true); code != 200 {
		t.Fatalf("add: %d %s", code, body["error"])
	}
	// lookup
	code, body := e.call("GET", "/api/items/lookup?expression=groom", nil, true)
	if code != 200 {
		t.Fatalf("lookup = %d", code)
	}
	var lk ai.LookupResult
	raw, _ := json.Marshal(body)
	_ = json.Unmarshal(raw, &lk)
	if lk.Item == nil || lk.Item.Expression != "groom" || lk.Item.Meaning != "v. 培养（继任者）" {
		t.Fatalf("lookup item = %+v", lk.Item)
	}
	if len(lk.Item.Examples) != 1 {
		t.Fatalf("expected 1 example, got %d", len(lk.Item.Examples))
	}
	if code, body := e.call("GET", "/api/items/lookup?expression=nope", nil, true); code != 404 || !strings.Contains(string(body["error"]), "nope") {
		t.Fatalf("lookup missing = %d %s", code, body["error"])
	}
	// master：一个已有的、一个没有的；再来一次 → already
	code, body = e.call("POST", "/api/master", map[string]any{"expressions": []string{"groom", "important"}}, true)
	if code != 200 {
		t.Fatalf("master = %d", code)
	}
	var m struct{ Results []ai.MasterResult }
	_ = json.Unmarshal(body["results"], &m.Results)
	if len(m.Results) != 2 || m.Results[0].Action != "updated" || m.Results[1].Action != "added" {
		t.Fatalf("master results = %+v", m.Results)
	}
	_, body = e.call("POST", "/api/master", map[string]any{"expressions": []string{"groom"}}, true)
	_ = json.Unmarshal(body["results"], &m.Results)
	if m.Results[0].Action != "already" {
		t.Fatalf("second master = %+v", m.Results)
	}
	// 已掌握的词再提交只合并，不变新词
	_, body = e.call("POST", "/api/items?strict=1", map[string]any{"sentences": []any{map[string]any{
		"items": []any{map[string]any{"type": "word", "expression": "important", "meaning": "adj. 重要的"}},
	}}}, true)
	var r store.AddResult
	_ = json.Unmarshal(body["merged"], &r.Merged)
	if len(r.Merged) != 1 {
		t.Fatalf("mastered word should merge: %s", body["merged"])
	}
	// undo
	_, body = e.call("POST", "/api/master", map[string]any{"expressions": []string{"groom", "zzz"}, "undo": true}, true)
	_ = json.Unmarshal(body["results"], &m.Results)
	if m.Results[0].Action != "restored" || m.Results[1].Action != "missing" {
		t.Fatalf("undo = %+v", m.Results)
	}
	// 例句：第二条句子挂到 groom 上，再按序号删
	_, _ = e.call("POST", "/api/items?strict=1", map[string]any{"sentences": []any{map[string]any{
		"text": "He is grooming a successor.", "items": []any{map[string]any{"type": "word", "expression": "groom", "meaning": "v. 培养"}},
	}}}, true)
	_, body = e.call("GET", "/api/items/lookup?expression=groom", nil, true)
	raw, _ = json.Marshal(body)
	_ = json.Unmarshal(raw, &lk)
	if len(lk.Item.Examples) != 2 {
		t.Fatalf("expected 2 examples, got %d", len(lk.Item.Examples))
	}
	// 不给 n 也不给 all → 400 并列出例句
	if code, body := e.call("POST", "/api/examples/delete", map[string]any{"expression": "groom"}, true); code != 400 || !strings.Contains(string(body["error"]), "1. ") {
		t.Fatalf("delete example without n = %d %s", code, body["error"])
	}
	code, body = e.call("POST", "/api/examples/delete", map[string]any{"expression": "groom", "n": 2}, true)
	var ex ai.ExampleDeleteResult
	_ = json.Unmarshal(body["deleted"], &ex.Deleted)
	_ = json.Unmarshal(body["remaining"], &ex.Remaining)
	if code != 200 || len(ex.Deleted) != 1 || ex.Remaining != 1 {
		t.Fatalf("delete example = %d %s", code, body)
	}
	// delete by expression
	code, body = e.call("POST", "/api/items/delete", map[string]any{"expressions": []string{"groom", "resignation", "nope"}}, true)
	var del ai.DeleteResult
	raw, _ = json.Marshal(body)
	_ = json.Unmarshal(raw, &del)
	if code != 200 || len(del.Deleted) != 2 || len(del.Missing) != 1 {
		t.Fatalf("delete = %d %s", code, body)
	}
	if code, _ := e.call("GET", "/api/items/lookup?expression=groom", nil, true); code != 404 {
		t.Fatalf("deleted item should be gone, got %d", code)
	}
}

func TestPrefsPatchAndDue(t *testing.T) {
	e := newEnv(t)
	code, body := e.call("PATCH", "/api/prefs", map[string]any{"difficulty": "考研", "max_per_sentence": 4, "add_topic": []string{"商业"}}, true)
	if code != 200 {
		t.Fatalf("patch = %d %s", code, body["error"])
	}
	var up ai.PrefsUpdate
	raw, _ := json.Marshal(body)
	_ = json.Unmarshal(raw, &up)
	if fmt.Sprint(up.Changed) != "[difficulty max_per_sentence topics]" || up.Preferences.MaxPerSentence != 4 {
		t.Fatalf("patch result = %+v", up)
	}
	// 没变化 → changed 为空，不报错
	_, body = e.call("PATCH", "/api/prefs", map[string]any{"difficulty": "考研"}, true)
	_ = json.Unmarshal(body["changed"], &up.Changed)
	if len(up.Changed) != 0 {
		t.Fatalf("no-op patch changed = %v", up.Changed)
	}
	// remove_topic
	_, body = e.call("PATCH", "/api/prefs", map[string]any{"remove_topic": []string{"商业"}}, true)
	_ = json.Unmarshal(body["preferences"], &up.Preferences)
	if len(up.Preferences.Topics) != 0 {
		t.Fatalf("topics after remove = %v", up.Preferences.Topics)
	}
	// due / list
	code, body = e.call("GET", "/api/due", nil, true)
	if code != 200 || !strings.Contains(string(body["today"]), "20") {
		t.Fatalf("due = %d %s", code, body)
	}
	if code, _ := e.call("POST", "/api/items?strict=1", samplePayload, true); code != 200 {
		t.Fatal()
	}
	code, body = e.call("GET", "/api/items?q=groom&type=word", nil, true)
	if code != 200 || !strings.Contains(string(body["total"]), "1") {
		t.Fatalf("list = %d %s", code, body)
	}
	// 非法 JSON → 400
	if code, _ := e.call("POST", "/api/items", "{{{", true); code != 400 {
		t.Fatalf("bad json = %d", code)
	}
}

// 当天再练的卡片插回队列哪里（中间隔几张别的词）由服务端算好随 /api/review 返回，前端只负责插队。
func TestReviewReturnsGap(t *testing.T) {
	e := newEnv(t)
	if code, body := e.call("POST", "/api/items?strict=1", samplePayload, true); code != 200 {
		t.Fatalf("add: %d %s", code, body["error"])
	}
	var res struct {
		Again   bool                `json:"again"`
		Gap     int                 `json:"gap"`
		Preview sched.Preview       `json:"preview"`
		Example *store.ShownExample `json:"example"`
	}
	review := func(id int, grade string) {
		t.Helper()
		code, body := e.call("POST", "/api/review", map[string]any{"item_id": id, "grade": grade}, true)
		if code != 200 {
			t.Fatalf("review %d %s: %d %s", id, grade, code, body["error"])
		}
		raw, _ := json.Marshal(body)
		_ = json.Unmarshal(raw, &res)
	}
	review(1, "unknown") // 新词不认识：还要答对 2 次，最短间隔；再抽一句例句
	if !res.Again || res.Gap != 2 || res.Preview.Know != "今天再练" || res.Example == nil {
		t.Fatalf("unknown on a new item: %+v", res)
	}
	review(1, "know") // 第一次答对：还剩 1 次
	if !res.Again || res.Gap != 6 || res.Preview.Know != "明天" {
		t.Fatalf("first hit: %+v", res)
	}
	review(1, "know") // 第二次答对：今天不再出现
	if res.Again || res.Gap != 0 {
		t.Fatalf("second hit: %+v", res)
	}
	review(2, "fuzzy") // 模糊 = 认识的间隔 × fuzzy_factor（6 × 0.5）
	if !res.Again || res.Gap != 3 {
		t.Fatalf("fuzzy on a new item: %+v", res)
	}
	// 删除不存在的例句 → 404，不是 500
	if code, _ := e.call("DELETE", "/api/examples/9999", nil, true); code != 404 {
		t.Fatalf("missing example = %d, want 404", code)
	}
}
