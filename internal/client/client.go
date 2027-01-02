// Package client 是 wordbox 服务的 HTTP 客户端，实现 ai.Backend。
// wordbox mcp（stdio 代理）用它把 MCP 工具调用转成对远端服务的 API 请求。
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"wordbox/internal/ai"
	"wordbox/internal/store"
)

// Client 调用 wordbox 的 /api。
type Client struct {
	base  string
	token string
	http  *http.Client
}

// New 创建客户端；baseURL 形如 https://wordbox.example.com（不带结尾斜杠）。
func New(baseURL, token string) *Client {
	return &Client{
		base:  strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		token: strings.TrimSpace(token),
		http:  &http.Client{Timeout: 30 * time.Second},
	}
}

// Ping 检查服务可达且 token 有效（调用需要认证的 /api/me）。
func (c *Client) Ping(ctx context.Context) error {
	var me struct {
		Username string `json:"username"`
	}
	return c.call(ctx, http.MethodGet, "/api/me", nil, nil, &me)
}

func (c *Client) call(ctx context.Context, method, path string, query url.Values, body, out any) error {
	if c.base == "" || c.token == "" {
		return errors.New("没有配置 WORDBOX_URL / WORDBOX_TOKEN")
	}
	u := c.base + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("连不上 wordbox（%s）: %w", c.base, err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 64<<20))
	if res.StatusCode/100 != 2 {
		return decodeError(res.StatusCode, raw)
	}
	if out == nil || len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("响应不是合法 JSON: %w", err)
	}
	return nil
}

// decodeError 把服务的 {"error": ...} 还原成 Go 错误，保留 not found / invalid / 校验失败 / 限速的语义。
func decodeError(status int, raw []byte) error {
	var body struct {
		Error    string   `json:"error"`
		Warnings []string `json:"warnings"`
	}
	_ = json.Unmarshal(raw, &body)
	msg := strings.TrimSpace(body.Error)
	if msg == "" {
		msg = strings.TrimSpace(string(raw))
		if msg == "" {
			msg = http.StatusText(status)
		}
	}
	switch {
	case status == http.StatusUnauthorized:
		return fmt.Errorf("token 无效或已轮换（401）: %s", msg)
	case status == http.StatusTooManyRequests:
		return fmt.Errorf("%w: %s", store.ErrInvalid, msg)
	case status == http.StatusNotFound:
		return fmt.Errorf("%w: %s", store.ErrNotFound, msg)
	case status == http.StatusBadRequest && len(body.Warnings) > 0:
		return &ai.ValidationError{Warnings: body.Warnings}
	case status == http.StatusBadRequest:
		return fmt.Errorf("%w: %s", store.ErrInvalid, msg)
	}
	return fmt.Errorf("wordbox 返回 %d: %s", status, msg)
}

func (c *Client) Add(p store.Payload, opts ai.AddOptions) (*store.AddResult, error) {
	q := url.Values{}
	if opts.Strict {
		q.Set("strict", "1")
	}
	if opts.Force {
		q.Set("force", "1")
	}
	var out store.AddResult
	err := c.call(context.Background(), http.MethodPost, "/api/items", q, p, &out)
	return &out, err
}

func (c *Client) Due() (*ai.Due, error) {
	var out ai.Due
	err := c.call(context.Background(), http.MethodGet, "/api/due", nil, nil, &out)
	return &out, err
}

func (c *Client) List(f store.ItemFilter) (*ai.ListResult, error) {
	q := url.Values{}
	set := func(k, v string) {
		if v != "" {
			q.Set(k, v)
		}
	}
	set("q", f.Q)
	set("type", f.Type)
	set("status", f.Status)
	set("sort", f.Sort)
	if f.Limit > 0 {
		q.Set("limit", strconv.Itoa(f.Limit))
	}
	if f.Offset > 0 {
		q.Set("offset", strconv.Itoa(f.Offset))
	}
	var out ai.ListResult
	err := c.call(context.Background(), http.MethodGet, "/api/items", q, nil, &out)
	return &out, err
}

func (c *Client) Lookup(expression, lang string) (*ai.LookupResult, error) {
	q := url.Values{"expression": {expression}}
	if lang != "" {
		q.Set("lang", lang)
	}
	var out ai.LookupResult
	err := c.call(context.Background(), http.MethodGet, "/api/items/lookup", q, nil, &out)
	return &out, err
}

func (c *Client) GetPrefs() (store.Preferences, error) {
	var out store.Preferences
	err := c.call(context.Background(), http.MethodGet, "/api/prefs", nil, nil, &out)
	return out, err
}

func (c *Client) PatchPrefs(patch store.PrefPatch) (*ai.PrefsUpdate, error) {
	var out ai.PrefsUpdate
	err := c.call(context.Background(), http.MethodPatch, "/api/prefs", nil, patch, &out)
	return &out, err
}

func (c *Client) Master(expressions []string, lang string, undo bool) ([]ai.MasterResult, error) {
	var out struct {
		Results []ai.MasterResult `json:"results"`
	}
	err := c.call(context.Background(), http.MethodPost, "/api/master", nil,
		map[string]any{"expressions": expressions, "lang": lang, "undo": undo}, &out)
	return out.Results, err
}

func (c *Client) Delete(expressions []string, lang string) (*ai.DeleteResult, error) {
	var out ai.DeleteResult
	err := c.call(context.Background(), http.MethodPost, "/api/items/delete", nil,
		map[string]any{"expressions": expressions, "lang": lang}, &out)
	return &out, err
}

func (c *Client) DeleteExample(expression, lang string, n int, all bool) (*ai.ExampleDeleteResult, error) {
	var out ai.ExampleDeleteResult
	err := c.call(context.Background(), http.MethodPost, "/api/examples/delete", nil,
		map[string]any{"expression": expression, "lang": lang, "n": n, "all": all}, &out)
	return &out, err
}

func (c *Client) Stats() (*store.Stats, error) {
	var out store.Stats
	err := c.call(context.Background(), http.MethodGet, "/api/stats", nil, nil, &out)
	return &out, err
}
