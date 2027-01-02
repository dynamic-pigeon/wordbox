package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"wordbox/internal/ai"
	"wordbox/internal/api"
	"wordbox/internal/auth"
	"wordbox/internal/client"
	"wordbox/internal/store"
)

const testToken = "mcp-test-token"

// exercise 对一个 backend 跑一遍全部工具；in-process 和经 HTTP 的 client 都要能过。
func exercise(t *testing.T, b ai.Backend, label string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	srv := NewServer(b, "test")
	t1, t2 := mcp.NewInMemoryTransports()
	if _, err := srv.Connect(ctx, t1, nil); err != nil {
		t.Fatal(err)
	}
	c := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	cs, err := c.Connect(ctx, t2, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()

	tools, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, tl := range tools.Tools {
		names[tl.Name] = true
		if tl.InputSchema == nil {
			t.Errorf("%s: tool %q has no input schema", label, tl.Name)
		}
	}
	for _, want := range []string{"add", "due", "list", "lookup", "get_prefs", "update_prefs", "master", "delete", "delete_example", "stats"} {
		if !names[want] {
			t.Errorf("%s: missing tool %q (have %v)", label, want, names)
		}
	}
	if names["review"] {
		t.Errorf("%s: must not expose review", label)
	}

	call := func(name string, args any) (*mcp.CallToolResult, map[string]any) {
		t.Helper()
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("%s: %s: %v", label, name, err)
		}
		var structured map[string]any
		if res.StructuredContent != nil {
			raw, _ := json.Marshal(res.StructuredContent)
			_ = json.Unmarshal(raw, &structured)
		}
		return res, structured
	}
	textOf := func(res *mcp.CallToolResult) string {
		if len(res.Content) == 0 {
			return ""
		}
		tc, _ := res.Content[0].(*mcp.TextContent)
		return tc.Text
	}

	// strict 默认开启：句里没有的表达被拒
	res, _ := call("add", map[string]any{"sentences": []any{map[string]any{
		"text":  "She's as stubborn as a mule.",
		"items": []any{map[string]any{"type": "phrase", "expression": "foot the bill", "meaning": "付账"}},
	}}})
	if !res.IsError || !strings.Contains(textOf(res), "foot the bill") {
		t.Errorf("%s: strict add should fail with warning, got isError=%v text=%q", label, res.IsError, textOf(res))
	}
	res, out := call("add", map[string]any{"sentences": []any{map[string]any{
		"text": "Her resignation took everyone by surprise.", "translation": "她的辞职让所有人意外。",
		"items": []any{
			map[string]any{"type": "word", "expression": "resignation", "meaning": "n. 辞职", "ipa": "/ˌrezɪɡˈneɪʃn/"},
			map[string]any{"type": "phrase", "expression": "take sb by surprise", "meaning": "使某人措手不及", "match": "took sb by surprise"},
		},
	}}})
	if res.IsError {
		t.Fatalf("%s: add failed: %q", label, textOf(res))
	}
	if s := textOf(res); !strings.Contains(s, "已收录 2 条（新增 2，合并 0）") || !strings.Contains(s, "resignation") {
		t.Errorf("%s: add text = %q", label, s)
	}
	if out["summary"] == nil || out["result"] == nil {
		t.Errorf("%s: add structured = %v", label, out)
	}

	res, _ = call("due", map[string]any{})
	if res.IsError || !strings.Contains(textOf(res), "今日队列") {
		t.Errorf("%s: due = %q", label, textOf(res))
	}
	res, _ = call("list", map[string]any{"q": "resignation", "type": "word"})
	if res.IsError || !strings.Contains(textOf(res), "共 1 条") || !strings.Contains(textOf(res), "resignation") {
		t.Errorf("%s: list = %q", label, textOf(res))
	}
	res, out = call("lookup", map[string]any{"expression": "resignation"})
	if res.IsError || !strings.Contains(textOf(res), "#") || !strings.Contains(textOf(res), "例句") {
		t.Errorf("%s: lookup = %q", label, textOf(res))
	}
	if out["item"] == nil {
		t.Errorf("%s: lookup structured = %v", label, out)
	}
	res, _ = call("lookup", map[string]any{"expression": "does-not-exist"})
	if !res.IsError || !strings.Contains(textOf(res), "does-not-exist") {
		t.Errorf("%s: lookup missing should be an error mentioning it: %q", label, textOf(res))
	}

	res, out = call("get_prefs", map[string]any{})
	if res.IsError || !strings.Contains(textOf(res), "每句上限  6") {
		t.Errorf("%s: get_prefs = %q", label, textOf(res))
	}
	res, out = call("update_prefs", map[string]any{"difficulty": "考研", "max_per_sentence": 4, "add_topic": []string{"商业"}, "note": "用户：多记商业类搭配"})
	if res.IsError || !strings.Contains(textOf(res), "已更新偏好") || !strings.Contains(textOf(res), "difficulty") {
		t.Errorf("%s: update_prefs = %q", label, textOf(res))
	}
	if changed, _ := out["changed"].([]any); len(changed) < 3 {
		t.Errorf("%s: update_prefs changed = %v", label, out["changed"])
	}
	res, _ = call("get_prefs", map[string]any{})
	if !strings.Contains(textOf(res), "每句上限  4") || !strings.Contains(textOf(res), "考研") || !strings.Contains(textOf(res), "商业") {
		t.Errorf("%s: prefs after update = %q", label, textOf(res))
	}

	res, out = call("master", map[string]any{"expressions": []any{"resignation", "important"}})
	if res.IsError || !strings.Contains(textOf(res), "resignation 已标记为已掌握") || !strings.Contains(textOf(res), "important 已标记为已掌握（新建") {
		t.Errorf("%s: master = %q", label, textOf(res))
	}
	if results, _ := out["results"].([]any); len(results) != 2 {
		t.Errorf("%s: master structured = %v", label, out)
	}
	res, _ = call("master", map[string]any{"expressions": []any{"resignation"}, "undo": true})
	if res.IsError || !strings.Contains(textOf(res), "已恢复为学习中") {
		t.Errorf("%s: master undo = %q", label, textOf(res))
	}

	// 再加一句给 resignation 挂第二条例句，然后按序号删
	_, _ = call("add", map[string]any{"sentences": []any{map[string]any{
		"text": "His resignation came as no surprise.", "items": []any{map[string]any{"type": "word", "expression": "resignation", "meaning": "n. 辞职"}},
	}}})
	res, _ = call("delete_example", map[string]any{"expression": "resignation", "n": 2})
	if res.IsError || !strings.Contains(textOf(res), "已删除第 2 条例句") || !strings.Contains(textOf(res), "还剩 1 条") {
		t.Errorf("%s: delete_example = %q", label, textOf(res))
	}
	res, _ = call("delete", map[string]any{"expressions": []any{"resignation", "take sb by surprise", "nope"}})
	if res.IsError || !strings.Contains(textOf(res), "已删除") || !strings.Contains(textOf(res), "词库中没有：nope") {
		t.Errorf("%s: delete = %q", label, textOf(res))
	}
	res, _ = call("stats", map[string]any{})
	if res.IsError || !strings.Contains(textOf(res), "词库") {
		t.Errorf("%s: stats = %q", label, textOf(res))
	}
}

func TestToolsInProcess(t *testing.T) {
	st, a := newBackend(t)
	exercise(t, api.New(st, a, nil, "test"), "in-process")
}

func TestToolsViaHTTPClient(t *testing.T) {
	st, a := newBackend(t)
	ts := httptest.NewServer(api.New(st, a, nil, "test"))
	defer ts.Close()
	exercise(t, client.New(ts.URL, testToken), "http-client")
}

// 服务端自己的 /mcp 端点：SDK 客户端经 streamable HTTP 直连，Bearer 认证。
func TestStreamableHTTPEndpoint(t *testing.T) {
	st, a := newBackend(t)
	s := api.New(st, a, nil, "test")
	s.SetMCP(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return NewServer(s, "test") }, nil))
	ts := httptest.NewServer(s)
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// 没有 token → 401
	bad := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "0"}, nil)
	if _, err := bad.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: ts.URL + "/mcp"}, nil); err == nil {
		t.Fatal("connect without token should fail")
	}

	hc := &http.Client{Transport: bearerRT{token: testToken, base: http.DefaultTransport}}
	c := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "0"}, nil)
	cs, err := c.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: ts.URL + "/mcp", HTTPClient: hc}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	tools, err := cs.ListTools(ctx, nil)
	if err != nil || len(tools.Tools) != 10 {
		t.Fatalf("tools over http: %v %d", err, len(tools.Tools))
	}
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "add", Arguments: map[string]any{
		"sentences": []any{map[string]any{"text": "It was a close call.", "items": []any{map[string]any{"type": "phrase", "expression": "a close call", "meaning": "千钧一发"}}}},
	}})
	if err != nil || res.IsError {
		t.Fatalf("add over http: %v %v", err, res)
	}
	res, err = cs.CallTool(ctx, &mcp.CallToolParams{Name: "lookup", Arguments: map[string]any{"expression": "a close call"}})
	if err != nil || res.IsError {
		t.Fatalf("lookup over http: %v", err)
	}
}

type bearerRT struct {
	token string
	base  http.RoundTripper
}

func (r bearerRT) RoundTrip(req *http.Request) (*http.Response, error) {
	req2 := req.Clone(req.Context())
	req2.Header.Set("Authorization", "Bearer "+r.token)
	return r.base.RoundTrip(req2)
}

func newBackend(t *testing.T) (*store.Store, *auth.Auth) {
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
	return st, a
}
