// Package api 提供 JSON 接口与前端静态资源。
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
	"strconv"
	"strings"
	"time"

	"wordbox/internal/sched"
	"wordbox/internal/store"
)

// Server HTTP 服务。
type Server struct {
	st     *store.Store
	static fs.FS
	mux    *http.ServeMux
}

// New 创建服务；static 为前端构建产物根目录。
func New(st *store.Store, static fs.FS) *Server {
	s := &Server{st: st, static: static, mux: http.NewServeMux()}
	m := s.mux
	m.HandleFunc("GET /api/health", s.health)
	m.HandleFunc("GET /api/dashboard", s.dashboard)
	m.HandleFunc("GET /api/stats", s.stats)
	m.HandleFunc("GET /api/session", s.session)
	m.HandleFunc("POST /api/review", s.review)
	m.HandleFunc("POST /api/review/undo", s.undo)
	m.HandleFunc("GET /api/items", s.listItems)
	m.HandleFunc("POST /api/items", s.addItems)
	m.HandleFunc("GET /api/items/{id}", s.getItem)
	m.HandleFunc("PUT /api/items/{id}", s.updateItem)
	m.HandleFunc("DELETE /api/items/{id}", s.deleteItem)
	m.HandleFunc("DELETE /api/examples/{id}", s.deleteExample)
	m.HandleFunc("POST /api/items/{id}/status", s.itemStatus)
	m.HandleFunc("POST /api/items/{id}/reset", s.itemReset)
	m.HandleFunc("POST /api/items/{id}/due", s.itemDue)
	m.HandleFunc("GET /api/items/{id}/log", s.itemLog)
	m.HandleFunc("GET /api/settings", s.getSettings)
	m.HandleFunc("PUT /api/settings", s.putSettings)
	m.HandleFunc("GET /api/prefs", s.getPrefs)
	m.HandleFunc("PUT /api/prefs", s.putPrefs)
	m.HandleFunc("GET /api/export", s.export)
	m.HandleFunc("POST /api/import", s.importData)
	m.HandleFunc("GET /api/sentences", s.sentences)
	m.HandleFunc("/", s.handleStatic)
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	rw := &statusWriter{ResponseWriter: w, status: 200}
	s.mux.ServeHTTP(rw, r)
	if !strings.HasPrefix(r.URL.Path, "/assets/") && r.URL.Path != "/api/health" {
		log.Printf("%s %s %d %s", r.Method, r.URL.Path, rw.status, time.Since(start).Round(time.Millisecond))
	}
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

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
	status := http.StatusBadRequest
	if errors.Is(err, store.ErrNotFound) {
		status = http.StatusNotFound
	} else if !errors.Is(err, store.ErrInvalid) {
		status = http.StatusInternalServerError
	}
	writeJSON(w, status, map[string]string{"error": err.Error()})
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
	writeJSON(w, 200, map[string]any{"ok": true, "db": s.st.Path})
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

func (s *Server) stats(w http.ResponseWriter, r *http.Request) {
	st, err := s.settings()
	if err != nil {
		fail(w, err)
		return
	}
	out, err := s.st.Stats(st, s.st.Today())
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
	writeJSON(w, 200, map[string]any{"item": item, "log_id": logID, "again": item.AgainToday,
		"preview": store.PreviewFor(st.Sched, *item, s.st.Now(), s.st.Today())})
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
	limit, _ := strconv.Atoi(q.Get("limit"))
	offset, _ := strconv.Atoi(q.Get("offset"))
	items, total, err := s.st.ListItems(store.ItemFilter{
		Q: q.Get("q"), Type: q.Get("type"), Status: q.Get("status"), Sort: q.Get("sort"), Limit: limit, Offset: offset,
	})
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"items": items, "total": total})
}

func (s *Server) addItems(w http.ResponseWriter, r *http.Request) {
	var p store.Payload
	if err := readJSON(r, &p); err != nil {
		fail(w, fmt.Errorf("%w: %v", store.ErrInvalid, err))
		return
	}
	st, err := s.settings()
	if err != nil {
		fail(w, err)
		return
	}
	res, err := s.st.AddPayload(p, st.Sched)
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

func (s *Server) getPrefs(w http.ResponseWriter, r *http.Request) {
	p, err := s.st.GetPreferences()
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
	var probe struct {
		Items []json.RawMessage `json:"items"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		fail(w, fmt.Errorf("%w: 不是合法 JSON: %v", store.ErrInvalid, err))
		return
	}
	st, _ := s.settings()
	// 兼容两种格式：完整导出（items[].expression 为对象）或 add 命令的 payload（items[].type + expression）。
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
		fail(w, fmt.Errorf("%w: %v", store.ErrInvalid, err))
		return
	}
	res, err := s.st.AddPayload(p, st.Sched)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"added": len(res.Added), "merged": len(res.Merged), "result": res, "mode": "payload"})
}

func (s *Server) sentences(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	offset, _ := strconv.Atoi(q.Get("offset"))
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

func (s *Server) handleStatic(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		fail(w, fmt.Errorf("%w: 未知接口", store.ErrNotFound))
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
