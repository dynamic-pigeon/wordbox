// Package api 提供 HTTP 接口：JSON API（/api/*）、MCP（/mcp）与前端静态资源。
//
// 所有 /api/*（除 health、login）与 /mcp 都要认证：浏览器用登录 Cookie，程序用 Bearer token。
// Server 同时实现 ai.Backend，服务端的 MCP 直接落在这些方法上。
package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"wordbox/internal/ai"
	"wordbox/internal/auth"
	"wordbox/internal/sched"
	"wordbox/internal/store"
)

// Server HTTP 服务。
type Server struct {
	st      *store.Store
	auth    *auth.Auth
	static  fs.FS
	mux     *http.ServeMux
	mcp     http.Handler
	version string
}

// New 创建服务；static 为前端构建产物根目录（nil 则只提供 API）。
func New(st *store.Store, a *auth.Auth, static fs.FS, version string) *Server {
	s := &Server{st: st, auth: a, static: static, mux: http.NewServeMux(), version: version}
	m := s.mux
	m.HandleFunc("GET /api/health", s.health)
	m.HandleFunc("POST /api/login", s.login)
	m.HandleFunc("POST /api/logout", s.logout)
	m.HandleFunc("GET /api/me", s.me)
	m.HandleFunc("GET /api/dashboard", s.dashboard)
	m.HandleFunc("GET /api/due", s.due)
	m.HandleFunc("GET /api/stats", s.stats)
	m.HandleFunc("GET /api/session", s.session)
	m.HandleFunc("POST /api/review", s.review)
	m.HandleFunc("POST /api/review/undo", s.undo)
	m.HandleFunc("GET /api/items", s.listItems)
	m.HandleFunc("POST /api/items", s.addItems)
	m.HandleFunc("POST /api/items/delete", s.deleteItemsByExpression)
	m.HandleFunc("GET /api/items/lookup", s.lookup)
	m.HandleFunc("GET /api/items/{id}", s.getItem)
	m.HandleFunc("PUT /api/items/{id}", s.updateItem)
	m.HandleFunc("DELETE /api/items/{id}", s.deleteItem)
	m.HandleFunc("DELETE /api/examples/{id}", s.deleteExample)
	m.HandleFunc("POST /api/examples/delete", s.deleteExampleByExpression)
	m.HandleFunc("POST /api/master", s.master)
	m.HandleFunc("POST /api/items/{id}/status", s.itemStatus)
	m.HandleFunc("POST /api/items/{id}/reset", s.itemReset)
	m.HandleFunc("POST /api/items/{id}/due", s.itemDue)
	m.HandleFunc("GET /api/items/{id}/log", s.itemLog)
	m.HandleFunc("GET /api/settings", s.getSettings)
	m.HandleFunc("PUT /api/settings", s.putSettings)
	m.HandleFunc("GET /api/prefs", s.getPrefs)
	m.HandleFunc("PUT /api/prefs", s.putPrefs)
	m.HandleFunc("PATCH /api/prefs", s.patchPrefs)
	m.HandleFunc("GET /api/export", s.export)
	m.HandleFunc("POST /api/import", s.importData)
	m.HandleFunc("GET /api/sentences", s.sentences)
	m.HandleFunc("/mcp", s.handleMCP)
	m.HandleFunc("/", s.handleStatic)
	return s
}

var _ ai.Backend = (*Server)(nil)

// SetMCP 挂上 MCP 处理器（streamable HTTP）；不挂则 /mcp 返回 404。
func (s *Server) SetMCP(h http.Handler) { s.mcp = h }

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	rw := &statusWriter{ResponseWriter: w, status: 200}
	s.route(rw, r)
	if !strings.HasPrefix(r.URL.Path, "/assets/") && r.URL.Path != "/api/health" {
		log.Printf("%s %s %d %s", r.Method, r.URL.Path, rw.status, time.Since(start).Round(time.Millisecond))
	}
}

// route 决定一个请求是否需要认证：静态文件、health、login 公开，其余 /api/* 与 /mcp 都要登录。
func (s *Server) route(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	publicAPI := p == "/api/health" || p == "/api/login"
	if publicAPI || (!strings.HasPrefix(p, "/api/") && p != "/mcp") {
		s.mux.ServeHTTP(w, r)
		return
	}
	via := s.auth.Authenticate(r)
	if via == "" {
		if p == "/mcp" {
			w.Header().Set("WWW-Authenticate", `Bearer realm="wordbox"`)
		}
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "未登录：浏览器请登录，程序请在 Authorization 头里带上 Bearer token"})
		return
	}
	// Cookie 是浏览器自动带的，为防跨站伪造，带 Cookie 的写操作必须是 JSON（表单发不出这个 Content-Type）
	if via == "cookie" && r.Method != http.MethodGet && r.Method != http.MethodHead &&
		!strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		writeJSON(w, http.StatusUnsupportedMediaType, map[string]string{"error": "写请求需要 Content-Type: application/json"})
		return
	}
	if p == "/mcp" && via != "token" {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "MCP 只接受 Bearer token"})
		return
	}
	r.Header.Set("X-Wordbox-Auth", via)
	s.mux.ServeHTTP(w, r)
}

func (s *Server) handleMCP(w http.ResponseWriter, r *http.Request) {
	if s.mcp == nil {
		fail(w, fmt.Errorf("%w: MCP 未启用", store.ErrNotFound))
		return
	}
	s.mcp.ServeHTTP(w, r)
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

// Flush / Unwrap 让 http.ResponseController 能刷到 SSE / 流式响应（MCP 的 streamable HTTP 依赖这个）。
func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func readJSON(r *http.Request, v any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, 64<<20))
	return dec.Decode(v)
}

func fail(w http.ResponseWriter, err error) {
	body := map[string]any{"error": err.Error()}
	status := http.StatusBadRequest
	var ve *ai.ValidationError
	if errors.As(err, &ve) {
		body["warnings"] = ve.Warnings
		body["error"] = fmt.Sprintf("有 %d 个表达在原句里找不到，已整批拒绝", len(ve.Warnings))
		body["hint"] = "变形对不上 → 给该条加 \"match\": \"句中形式\"；确定来自这句 → \"force\": true"
	} else {
		switch {
		case errors.Is(err, store.ErrNotFound):
			status = http.StatusNotFound
		case errors.Is(err, store.ErrInvalid):
		case errors.Is(err, auth.ErrCredentials):
			status = http.StatusUnauthorized
		case errors.Is(err, auth.ErrLockedOut):
			var lo *auth.LockedOutError
			if errors.As(err, &lo) {
				w.Header().Set("Retry-After", strconv.Itoa(int(lo.RetryAfter.Round(time.Minute).Minutes())+1))
			}
			status = http.StatusTooManyRequests
		default:
			status = http.StatusInternalServerError
		}
	}
	writeJSON(w, status, body)
}

func (s *Server) pathID(r *http.Request) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("%w: 非法的 ID", store.ErrInvalid)
	}
	return id, nil
}

func (s *Server) settings() (store.Settings, error) {
	return s.st.GetSettings()
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"ok": true, "version": s.version})
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := readJSON(r, &req); err != nil {
		fail(w, fmt.Errorf("%w: %v", store.ErrInvalid, err))
		return
	}
	session, err := s.auth.Login(auth.ClientIP(r), req.Username, req.Password)
	if err != nil {
		log.Printf("login failed from %s: %v", auth.ClientIP(r), err)
		fail(w, err)
		return
	}
	s.auth.SetSessionCookie(w, r, session)
	writeJSON(w, 200, map[string]any{"ok": true, "username": s.auth.Username()})
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(auth.CookieName); err == nil {
		s.auth.Logout(c.Value)
	}
	s.auth.ClearSessionCookie(w, r)
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{
		"username": s.auth.Username(), "via": r.Header.Get("X-Wordbox-Auth"), "version": s.version,
		"data_dir": filepath.Dir(s.st.Path), "db": s.st.Path,
		"today": s.st.Today(), // 服务端的学习日：前端所有"今天"都以它为准
	})
}

func (s *Server) dashboard(w http.ResponseWriter, r *http.Request) {
	st, err := s.settings()
	if err != nil {
		fail(w, err)
		return
	}
	d, err := s.st.Dashboard(st, s.st.Today())
	if err != nil {
		fail(w, err)
		return
	}
	latest, _ := s.st.Latest(6)
	writeJSON(w, 200, map[string]any{"dashboard": d, "latest": latest})
}

func (s *Server) due(w http.ResponseWriter, r *http.Request) {
	d, err := s.Due()
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, d)
}

func (s *Server) review(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ItemID int64       `json:"item_id"`
		Grade  sched.Grade `json:"grade"`
	}
	if err := readJSON(r, &req); err != nil {
		fail(w, fmt.Errorf("%w: %v", store.ErrInvalid, err))
		return
	}
	st, err := s.settings()
	if err != nil {
		fail(w, err)
		return
	}
	item, logID, err := s.st.Review(req.ItemID, req.Grade, st.Sched, s.st.Now())
	if err != nil {
		fail(w, err)
		return
	}
	// 当天还会再来的词：再抽一句例句给下次出现用，并算好它该插回队列的位置（中间隔几张别的词）
	var example *store.ShownExample
	gap := 0
	if item.AgainToday {
		if example, err = s.st.RandomExample(req.ItemID); err != nil {
			fail(w, err)
			return
		}
		origin, err := s.st.OriginInterval(req.ItemID, s.st.Today())
		if err != nil {
			fail(w, err)
			return
		}
		gap = sched.RequeueGap(req.Grade, origin, item.Ease, item.RemainToday, st.Sched)
	}
	writeJSON(w, 200, map[string]any{"item": item, "log_id": logID, "again": item.AgainToday, "gap": gap,
		"preview": store.PreviewFor(st.Sched, *item, s.st.Now(), s.st.Today()), "example": example})
}

func (s *Server) undo(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID int64 `json:"id"`
	}
	if r.ContentLength != 0 {
		if err := readJSON(r, &req); err != nil {
			fail(w, fmt.Errorf("%w: %v", store.ErrInvalid, err))
			return
		}
	}
	item, err := s.st.Undo(req.ID)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"item": item})
}

func (s *Server) listItems(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, offset := atoiOr(q.Get("limit"), 200), atoiOr(q.Get("offset"), 0)
	res, err := s.List(store.ItemFilter{
		Q: q.Get("q"), Type: q.Get("type"), Status: q.Get("status"), Sort: q.Get("sort"), Limit: limit, Offset: offset,
	})
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, res)
}

func atoiOr(s string, def int) int {
	if s == "" {
		return def
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return def
	}
	return n
}

// Add 写入一句或多句话及其提取的词条（ai.Backend）。
func (s *Server) Add(p store.Payload, opts ai.AddOptions) (*store.AddResult, error) {
	total := 0
	for _, pk := range p.Sentences {
		total += len(pk.Items)
	}
	if total == 0 {
		return &store.AddResult{Added: []string{}, Merged: []string{}, Items: []store.Item{}, Entries: []store.AddEntry{}}, nil
	}
	// 校验：每个表达都要能在它所在的那句话里找到。给了 match 按 match 找；force 的条目不校验。
	var warnings, forced []string
	for _, pk := range p.Sentences {
		if strings.TrimSpace(pk.Text) == "" {
			continue
		}
		for _, in := range pk.Items {
			if in.Force || opts.Force {
				forced = append(forced, strings.TrimSpace(in.Expression))
				continue
			}
			needle := in.Expression
			if in.Match != "" {
				needle = in.Match
			}
			if miss := store.NotExtracted(pk.Text, needle); len(miss) > 0 {
				warnings = append(warnings, fmt.Sprintf("%s  ←  %s", needle, pk.Text))
			}
		}
	}
	if len(warnings) > 0 && opts.Strict {
		return nil, &ai.ValidationError{Warnings: warnings}
	}
	st, err := s.settings()
	if err != nil {
		return nil, err
	}
	res, err := s.st.AddPayload(p, st.Sched)
	if err != nil {
		return nil, err
	}
	res.Warnings, res.Forced = warnings, forced
	return res, nil
}

func (s *Server) addItems(w http.ResponseWriter, r *http.Request) {
	var p store.Payload
	if err := readJSON(r, &p); err != nil {
		fail(w, fmt.Errorf("%w: %v", store.ErrInvalid, err))
		return
	}
	q := r.URL.Query()
	res, err := s.Add(p, ai.AddOptions{Strict: q.Get("strict") == "1" || q.Get("strict") == "true", Force: q.Get("force") == "1" || q.Get("force") == "true"})
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, res)
}

// Due 今日任务摘要（ai.Backend）。
func (s *Server) Due() (*ai.Due, error) {
	st, err := s.settings()
	if err != nil {
		return nil, err
	}
	today := s.st.Today()
	d, err := s.st.Dashboard(st, today)
	if err != nil {
		return nil, err
	}
	sess, err := s.st.Session(st, today)
	if err != nil {
		return nil, err
	}
	return &ai.Due{
		Today: d.Today, Reviews: sess.Reviews, New: sess.New, Queue: d.Queue, DoneToday: d.DoneToday,
		DailyTotal: d.DailyTotal, LeftToday: d.LeftToday, Streak: d.Streak,
		Total: d.Total, Learning: d.Learning, Mastered: d.Mastered, Unlearned: d.New,
	}, nil
}

// List 词条列表（ai.Backend）。
func (s *Server) List(f store.ItemFilter) (*ai.ListResult, error) {
	items, total, err := s.st.ListItems(f)
	if err != nil {
		return nil, err
	}
	return &ai.ListResult{Items: items, Total: total, Q: f.Q, Type: f.Type, Status: f.Status}, nil
}

// Lookup 按表达精确查找词条（含例句与最近复习记录）（ai.Backend）。
func (s *Server) Lookup(expression, lang string) (*ai.LookupResult, error) {
	it, err := s.find(expression, lang)
	if err != nil {
		return nil, err
	}
	logs, _ := s.st.Logs(it.ID, 60)
	return &ai.LookupResult{Item: it, Logs: logs}, nil
}

func (s *Server) find(expression, lang string) (*store.Item, error) {
	expression = strings.TrimSpace(expression)
	if expression == "" {
		return nil, fmt.Errorf("%w: 表达为空", store.ErrInvalid)
	}
	it, err := s.st.GetItemByExpression(lang, expression)
	if errors.Is(err, store.ErrNotFound) {
		return nil, fmt.Errorf("%w: 词库里没有 %q", store.ErrNotFound, expression)
	}
	return it, err
}

func (s *Server) lookup(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	res, err := s.Lookup(q.Get("expression"), q.Get("lang"))
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) getItem(w http.ResponseWriter, r *http.Request) {
	id, err := s.pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	item, err := s.st.GetItem(id)
	if err != nil {
		fail(w, err)
		return
	}
	logs, _ := s.st.Logs(id, 60)
	writeJSON(w, 200, map[string]any{"item": item, "logs": logs})
}

func (s *Server) updateItem(w http.ResponseWriter, r *http.Request) {
	id, err := s.pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	var in store.ItemInput
	if err := readJSON(r, &in); err != nil {
		fail(w, fmt.Errorf("%w: %v", store.ErrInvalid, err))
		return
	}
	item, err := s.st.UpdateItem(id, in)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"item": item})
}

func (s *Server) deleteItem(w http.ResponseWriter, r *http.Request) {
	id, err := s.pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	if err := s.st.DeleteItem(id); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// Delete 按表达批量删除词条（ai.Backend）。
func (s *Server) Delete(expressions []string, lang string) (*ai.DeleteResult, error) {
	if lang == "" {
		lang = "en"
	}
	res := &ai.DeleteResult{Deleted: []ai.DeletedItem{}, Missing: []string{}}
	for _, e := range expressions {
		it, err := s.st.GetItemByExpression(lang, strings.TrimSpace(e))
		if errors.Is(err, store.ErrNotFound) {
			res.Missing = append(res.Missing, strings.TrimSpace(e))
			continue
		}
		if err != nil {
			return nil, err
		}
		if err := s.st.DeleteItem(it.ID); err != nil {
			return nil, err
		}
		res.Deleted = append(res.Deleted, ai.DeletedItem{Expression: it.Expression, ID: it.ID})
	}
	return res, nil
}

func (s *Server) deleteItemsByExpression(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Expressions []string `json:"expressions"`
		Lang        string   `json:"lang"`
	}
	if err := readJSON(r, &req); err != nil {
		fail(w, fmt.Errorf("%w: %v", store.ErrInvalid, err))
		return
	}
	if len(req.Expressions) == 0 {
		fail(w, fmt.Errorf("%w: expressions 不能为空", store.ErrInvalid))
		return
	}
	res, err := s.Delete(req.Expressions, req.Lang)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, res)
}

// DeleteExample 删除某词条的例句：all 删全部；否则 n 为序号（从 1 起，按 lookup 返回的 examples 顺序）（ai.Backend）。
func (s *Server) DeleteExample(expression, lang string, n int, all bool) (*ai.ExampleDeleteResult, error) {
	it, err := s.find(expression, lang)
	if err != nil {
		return nil, err
	}
	res := &ai.ExampleDeleteResult{Expression: it.Expression, Deleted: []int64{}}
	switch {
	case all:
		for _, ex := range it.Examples {
			if _, err := s.st.DeleteExampleByID(ex.ID); err != nil {
				return nil, err
			}
			res.Deleted = append(res.Deleted, ex.ID)
		}
	case n >= 1 && n <= len(it.Examples):
		if _, err := s.st.DeleteExampleByID(it.Examples[n-1].ID); err != nil {
			return nil, err
		}
		res.Deleted = append(res.Deleted, it.Examples[n-1].ID)
	default:
		var list strings.Builder
		for i, ex := range it.Examples {
			fmt.Fprintf(&list, "\n  %d. %s", i+1, ex.Text)
		}
		return nil, fmt.Errorf("%w: %s 有 %d 条例句，请用 n 指定序号（从 1 起）或 all=true：%s", store.ErrInvalid, it.Expression, len(it.Examples), list.String())
	}
	res.Remaining = len(it.Examples) - len(res.Deleted)
	return res, nil
}

func (s *Server) deleteExampleByExpression(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Expression string `json:"expression"`
		Lang       string `json:"lang"`
		N          int    `json:"n"`
		All        bool   `json:"all"`
	}
	if err := readJSON(r, &req); err != nil {
		fail(w, fmt.Errorf("%w: %v", store.ErrInvalid, err))
		return
	}
	res, err := s.DeleteExample(req.Expression, req.Lang, req.N, req.All)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) deleteExample(w http.ResponseWriter, r *http.Request) {
	id, err := s.pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	itemID, err := s.st.DeleteExampleByID(id)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "item_id": itemID})
}

// Master 标记 / 撤销已掌握（ai.Backend）。不存在的表达在标记时会新建一个已掌握的词条，
// 这样以后 AI 再提交它也只会合并、不会变成新词。
func (s *Server) Master(expressions []string, lang string, undo bool) ([]ai.MasterResult, error) {
	if lang == "" {
		lang = "en"
	}
	out := []ai.MasterResult{}
	for _, e := range expressions {
		e = strings.TrimSpace(e)
		if e == "" {
			continue
		}
		if undo {
			it, err := s.st.GetItemByExpression(lang, e)
			if errors.Is(err, store.ErrNotFound) {
				out = append(out, ai.MasterResult{Expression: e, Action: "missing"})
				continue
			}
			if err != nil {
				return nil, err
			}
			it, err = s.st.SetStatus(it.ID, sched.StatusLearning)
			if err != nil {
				return nil, err
			}
			out = append(out, ai.MasterResult{Expression: it.Expression, Action: "restored", ID: it.ID})
			continue
		}
		action, id, err := s.st.MarkMastered(lang, e)
		if err != nil {
			return nil, err
		}
		out = append(out, ai.MasterResult{Expression: e, Action: action, ID: id})
	}
	return out, nil
}

func (s *Server) master(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Expressions []string `json:"expressions"`
		Lang        string   `json:"lang"`
		Undo        bool     `json:"undo"`
	}
	if err := readJSON(r, &req); err != nil {
		fail(w, fmt.Errorf("%w: %v", store.ErrInvalid, err))
		return
	}
	if len(req.Expressions) == 0 {
		fail(w, fmt.Errorf("%w: expressions 不能为空", store.ErrInvalid))
		return
	}
	res, err := s.Master(req.Expressions, req.Lang, req.Undo)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"results": res})
}

func (s *Server) itemStatus(w http.ResponseWriter, r *http.Request) {
	id, err := s.pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	var req struct {
		Status    sched.Status `json:"status"`
		FromStudy bool         `json:"from_study"`
	}
	if err := readJSON(r, &req); err != nil {
		fail(w, fmt.Errorf("%w: %v", store.ErrInvalid, err))
		return
	}
	if req.FromStudy && req.Status == sched.StatusMastered {
		item, logID, err := s.st.MasterFromStudy(id, s.st.Now())
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"item": item, "log_id": logID})
		return
	}
	item, err := s.st.SetStatus(id, req.Status)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"item": item})
}

func (s *Server) itemReset(w http.ResponseWriter, r *http.Request) {
	id, err := s.pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	st, _ := s.settings()
	item, err := s.st.ResetItem(id, st.Sched)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"item": item})
}

func (s *Server) itemDue(w http.ResponseWriter, r *http.Request) {
	id, err := s.pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	item, err := s.st.MakeDue(id)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"item": item})
}

func (s *Server) itemLog(w http.ResponseWriter, r *http.Request) {
	id, err := s.pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	logs, err := s.st.Logs(id, 200)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"logs": logs})
}

func (s *Server) getSettings(w http.ResponseWriter, r *http.Request) {
	st, err := s.settings()
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, st)
}

func (s *Server) putSettings(w http.ResponseWriter, r *http.Request) {
	var st store.Settings
	if err := readJSON(r, &st); err != nil {
		fail(w, fmt.Errorf("%w: %v", store.ErrInvalid, err))
		return
	}
	saved, err := s.st.SaveSettings(st)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, saved)
}

// GetPrefs 读取 AI 的记录偏好（ai.Backend）。
func (s *Server) GetPrefs() (store.Preferences, error) {
	return s.st.GetPreferences()
}

func (s *Server) getPrefs(w http.ResponseWriter, r *http.Request) {
	p, err := s.GetPrefs()
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, p)
}

func (s *Server) putPrefs(w http.ResponseWriter, r *http.Request) {
	var p store.Preferences
	if err := readJSON(r, &p); err != nil {
		fail(w, fmt.Errorf("%w: %v", store.ErrInvalid, err))
		return
	}
	saved, err := s.st.SavePreferences(p)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, saved)
}

// PatchPrefs 只改补丁里给出的字段（ai.Backend）。
func (s *Server) PatchPrefs(patch store.PrefPatch) (*ai.PrefsUpdate, error) {
	p, changed, err := s.st.PatchPreferences(patch)
	if err != nil {
		return nil, err
	}
	if changed == nil {
		changed = []string{}
	}
	return &ai.PrefsUpdate{Preferences: p, Changed: changed}, nil
}

func (s *Server) patchPrefs(w http.ResponseWriter, r *http.Request) {
	var patch store.PrefPatch
	if err := readJSON(r, &patch); err != nil {
		fail(w, fmt.Errorf("%w: %v", store.ErrInvalid, err))
		return
	}
	res, err := s.PatchPrefs(patch)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) export(w http.ResponseWriter, r *http.Request) {
	format := r.URL.Query().Get("format")
	stamp := s.st.Now().Format("20060102-1504")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="wordbox-%s.%s"`, stamp, map[bool]string{true: "csv", false: "json"}[format == "csv"]))
	if format == "csv" {
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		if err := s.st.WriteCSV(w); err != nil {
			log.Printf("export csv: %v", err)
		}
		return
	}
	ex, err := s.st.Export()
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, ex)
}

func (s *Server) importData(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 256<<20))
	if err != nil {
		fail(w, fmt.Errorf("%w: %v", store.ErrInvalid, err))
		return
	}
	st, _ := s.settings()
	// 两种格式：完整导出（有 version）或 add 的 payload（sentences[].items）
	var ex store.Export
	if err := json.Unmarshal(raw, &ex); err == nil && ex.Version > 0 {
		added, merged, err := s.st.Import(&ex, st.Sched)
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"added": added, "merged": merged, "mode": "full"})
		return
	}
	var p store.Payload
	if err := json.Unmarshal(raw, &p); err != nil {
		fail(w, fmt.Errorf("%w: 不是合法的 wordbox 数据: %v", store.ErrInvalid, err))
		return
	}
	res, err := s.Add(p, ai.AddOptions{})
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"added": len(res.Added), "merged": len(res.Merged), "result": res, "mode": "payload"})
}

func (s *Server) sentences(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, offset := atoiOr(q.Get("limit"), 50), atoiOr(q.Get("offset"), 0)
	if limit <= 0 {
		limit = 50
	}
	list, err := s.st.Sentences(limit, offset)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"sentences": list})
}

// Stats 词库统计（ai.Backend）。
func (s *Server) Stats() (*store.Stats, error) {
	st, err := s.settings()
	if err != nil {
		return nil, err
	}
	return s.st.Stats(st, s.st.Today())
}

func (s *Server) stats(w http.ResponseWriter, r *http.Request) {
	out, err := s.Stats()
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, out)
}

func (s *Server) session(w http.ResponseWriter, r *http.Request) {
	st, err := s.settings()
	if err != nil {
		fail(w, err)
		return
	}
	out, err := s.st.Session(st, s.st.Today())
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, out)
}

func (s *Server) handleStatic(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		fail(w, fmt.Errorf("%w: 未知接口", store.ErrNotFound))
		return
	}
	if s.static == nil {
		http.NotFound(w, r)
		return
	}
	p := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if p == "" || p == "." {
		p = "index.html"
	}
	if _, err := fs.Stat(s.static, p); err != nil {
		p = "index.html" // SPA 回退
	}
	if _, err := fs.Stat(s.static, "index.html"); err != nil {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(notBuiltPage))
		return
	}
	if p == "index.html" {
		w.Header().Set("Cache-Control", "no-cache")
	} else {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	}
	http.ServeFileFS(w, r, s.static, p)
}

const notBuiltPage = `<!doctype html>
<html lang="zh-CN"><head><meta charset="utf-8"><title>wordbox</title>
<style>body{font-family:-apple-system,BlinkMacSystemFont,"Segoe UI","PingFang SC",sans-serif;background:#f5f5f7;color:#1d1d1f;display:grid;place-items:center;height:100vh;margin:0}
main{max-width:520px;padding:40px;background:#fff;border-radius:22px;box-shadow:0 4px 16px rgba(0,0,0,.06)}
h1{font-size:28px;margin:0 0 8px;letter-spacing:-.01em}p{color:#6e6e73;line-height:1.5}code{background:#f5f5f7;padding:2px 6px;border-radius:6px;font-size:14px}
pre{background:#f5f5f7;padding:14px 16px;border-radius:12px;font-size:14px;line-height:1.6;overflow:auto}</style></head>
<body><main><h1>前端未构建</h1><p>在源码目录执行：</p>
<pre>cd web && npm install && npm run build
go build -o wordbox ./cmd/wordbox</pre></main></body></html>`
