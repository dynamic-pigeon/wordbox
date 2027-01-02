// Package store 负责SQLite 持久化：词库、例句、复习记录与设置。
package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"wordbox/internal/sched"

	_ "modernc.org/sqlite"
)

// ErrNotFound 表示请求的记录不存在。
var ErrNotFound = errors.New("not found")

// ErrInvalid 表示输入不合法。
var ErrInvalid = errors.New("invalid input")

// Store 是一个 SQLite 词库。
type Store struct {
	db   *sql.DB
	Path string
	now  func() time.Time

	sweepMu sync.Mutex
	swept   string // 已经清理过复习记录的学习日（见 sweepBefore）
}

// Open 打开（必要时创建）数据库并建表。
func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	dsn := "file:" + filepath.ToSlash(path) +
		"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// 单连接串行访问，彻底避免 SQLITE_BUSY。
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	s := &Store{db: db, Path: path, now: time.Now}
	if err := s.initSchema(); err != nil {
		db.Close()
		return nil, err
	}
	if err := s.ensureSwept(s.Today()); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// Close 关闭数据库。
func (s *Store) Close() error { return s.db.Close() }

// Now 返回当前时间（测试可替换）。
func (s *Store) Now() time.Time { return s.now() }

// Today 返回当前学习日的日期字符串（凌晨 4 点前算前一天）。
func (s *Store) Today() string { return sched.DayOf(s.now()) }

type queryer interface {
	Query(query string, args ...any) (*sql.Rows, error)
	QueryRow(query string, args ...any) *sql.Row
	Exec(query string, args ...any) (sql.Result, error)
}

var _ queryer = (*sql.DB)(nil)
var _ queryer = (*sql.Tx)(nil)

var schema = []string{
	`CREATE TABLE IF NOT EXISTS sentences (
		id          INTEGER PRIMARY KEY AUTOINCREMENT,
		text        TEXT NOT NULL UNIQUE,
		translation TEXT NOT NULL DEFAULT '',
		source      TEXT NOT NULL DEFAULT '',
		created_at  TEXT NOT NULL
	)`,
	`CREATE TABLE IF NOT EXISTS items (
		id            INTEGER PRIMARY KEY AUTOINCREMENT,
		language      TEXT NOT NULL DEFAULT 'en',
		type          TEXT NOT NULL DEFAULT 'word' CHECK (type IN ('word','phrase','pattern')),
		expression    TEXT NOT NULL,
		normalized    TEXT NOT NULL,
		meaning       TEXT NOT NULL DEFAULT '',
		ipa           TEXT NOT NULL DEFAULT '',
		note          TEXT NOT NULL DEFAULT '',
		tags          TEXT NOT NULL DEFAULT '',
		status        TEXT NOT NULL DEFAULT 'new' CHECK (status IN ('new','learning','mastered')),
		ease          REAL NOT NULL DEFAULT 2.5,
		interval      INTEGER NOT NULL DEFAULT 0,
		repetitions   INTEGER NOT NULL DEFAULT 0,
		lapses        INTEGER NOT NULL DEFAULT 0,
		due           TEXT NOT NULL DEFAULT '',
		last_reviewed TEXT NOT NULL DEFAULT '',
		review_count  INTEGER NOT NULL DEFAULT 0,
		again_today   INTEGER NOT NULL DEFAULT 0,
		remain_today  INTEGER NOT NULL DEFAULT 0,
		sentence_id   INTEGER REFERENCES sentences(id) ON DELETE SET NULL,
		created_at    TEXT NOT NULL,
		updated_at    TEXT NOT NULL,
		UNIQUE (language, normalized)
	)`,
	`CREATE INDEX IF NOT EXISTS idx_items_status_due ON items(status, due)`,
	`CREATE INDEX IF NOT EXISTS idx_items_created ON items(created_at)`,
	`CREATE TABLE IF NOT EXISTS examples (
		id          INTEGER PRIMARY KEY AUTOINCREMENT,
		item_id     INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE,
		sentence_id INTEGER NOT NULL REFERENCES sentences(id) ON DELETE CASCADE,
		created_at  TEXT NOT NULL,
		match       TEXT NOT NULL DEFAULT '',
		UNIQUE (item_id, sentence_id)
	)`,
	`CREATE TABLE IF NOT EXISTS review_log (
		id             INTEGER PRIMARY KEY AUTOINCREMENT,
		item_id        INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE,
		day            TEXT NOT NULL DEFAULT '',
		grade          TEXT NOT NULL,
		ease_before    REAL NOT NULL,
		interval_before INTEGER NOT NULL,
		reps_before    INTEGER NOT NULL,
		lapses_before  INTEGER NOT NULL,
		status_before  TEXT NOT NULL,
		due_before     TEXT NOT NULL,
		ease_after     REAL NOT NULL,
		interval_after INTEGER NOT NULL,
		reps_after     INTEGER NOT NULL,
		lapses_after   INTEGER NOT NULL,
		status_after   TEXT NOT NULL,
		due_after      TEXT NOT NULL,
		reviewed_at    TEXT NOT NULL,
		again_before   INTEGER NOT NULL DEFAULT 0,
		remain_before  INTEGER NOT NULL DEFAULT 0,
		again_after    INTEGER NOT NULL DEFAULT 0,
		remain_after   INTEGER NOT NULL DEFAULT 0
	)`,
	`CREATE INDEX IF NOT EXISTS idx_review_log_item ON review_log(item_id, id)`,
	`CREATE INDEX IF NOT EXISTS idx_review_log_time ON review_log(reviewed_at)`,
	`CREATE TABLE IF NOT EXISTS meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)`,
}

func (s *Store) initSchema() error {
	for _, q := range schema {
		if _, err := s.db.Exec(q); err != nil {
			return fmt.Errorf("init schema: %w", err)
		}
	}
	// 旧库补上 review_log.day（学习日键），按 reviewed_at 回填，再建索引
	migrated := !s.hasColumn("review_log", "day")
	if migrated {
		if _, err := s.db.Exec(`ALTER TABLE review_log ADD COLUMN day TEXT NOT NULL DEFAULT ''`); err != nil {
			return fmt.Errorf("migrate review_log.day: %w", err)
		}
	}
	if err := s.backfillLogDays(); err != nil {
		return err
	}
	if _, err := s.db.Exec(`CREATE INDEX IF NOT EXISTS idx_review_log_day ON review_log(day, item_id, id)`); err != nil {
		return fmt.Errorf("init schema: %w", err)
	}
	if migrated {
		// 旧版的 review_count 按每次按键累加；按现在的口径（每个词每天只记第一次评价）重算一次
		if _, err := s.db.Exec(`UPDATE items SET review_count = (
			SELECT COUNT(*) FROM review_log r
			WHERE r.item_id=items.id AND r.status_after<>'mastered' AND r.id IN (` + firstPress + `))`); err != nil {
			return fmt.Errorf("migrate review_count: %w", err)
		}
	}
	// 没有设置记录时写入默认设置
	raw, _ := json.Marshal(DefaultSettings())
	if _, err := s.db.Exec(`INSERT OR IGNORE INTO meta(key, value) VALUES ('settings', ?)`, string(raw)); err != nil {
		return fmt.Errorf("init settings: %w", err)
	}
	return nil
}

func (s *Store) hasColumn(table, col string) bool {
	rows, err := s.db.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		var cid, notNull, pk int
		var name, typ string
		var def sql.NullString
		if err := rows.Scan(&cid, &name, &typ, &notNull, &def, &pk); err != nil {
			return false
		}
		if name == col {
			return true
		}
	}
	return false
}

// backfillLogDays 给没有学习日键的复习记录按 reviewed_at 补上 day。
func (s *Store) backfillLogDays() error {
	rows, err := s.db.Query(`SELECT id, reviewed_at FROM review_log WHERE day=''`)
	if err != nil {
		return err
	}
	type pending struct {
		id int64
		ts string
	}
	var list []pending
	for rows.Next() {
		var p pending
		if err := rows.Scan(&p.id, &p.ts); err != nil {
			rows.Close()
			return err
		}
		list = append(list, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, p := range list {
		if _, err := s.db.Exec(`UPDATE review_log SET day=? WHERE id=?`, logDay(p.ts), p.id); err != nil {
			return err
		}
	}
	return nil
}

// logDay 由复习记录的时间戳（RFC3339）得出学习日键；解析不了就取日期部分。
func logDay(ts string) string {
	if t, err := time.Parse(time.RFC3339, ts); err == nil {
		return sched.DayOf(t)
	}
	return dayOf(ts)
}

// Settings 应用设置。
type Settings struct {
	DailyTotal  int          `json:"daily_total"`  // 每日总量上限（复习 + 新学），0 = 不限
	DailyNew    int          `json:"daily_new"`    // 每日新词上限
	DailyReview int          `json:"daily_review"` // 每日复习上限，0 = 不限
	Sched       sched.Config `json:"sched"`
}

// DefaultSettings 默认设置。
func DefaultSettings() Settings {
	return Settings{DailyTotal: 0, DailyNew: 10, DailyReview: 0, Sched: sched.DefaultConfig()}
}

// GetSettings 读取设置（缺失字段用默认值补齐）。
func (s *Store) GetSettings() (Settings, error) {
	st := DefaultSettings()
	var raw string
	err := s.db.QueryRow(`SELECT value FROM meta WHERE key='settings'`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	if err := json.Unmarshal([]byte(raw), &st); err != nil {
		return DefaultSettings(), nil
	}
	if st.DailyNew < 0 {
		st.DailyNew = 0
	}
	if st.DailyReview < 0 {
		st.DailyReview = 0
	}
	if st.DailyTotal < 0 {
		st.DailyTotal = 0
	}
	return st, nil
}

// SaveSettings 保存设置。
func (s *Store) SaveSettings(st Settings) (Settings, error) {
	if st.DailyNew < 0 {
		st.DailyNew = 0
	}
	if st.DailyNew > 1000 {
		return st, fmt.Errorf("%w: daily_new 过大", ErrInvalid)
	}
	if st.DailyReview < 0 {
		st.DailyReview = 0
	}
	if st.DailyTotal < 0 {
		st.DailyTotal = 0
	}
	if st.DailyTotal > 10000 {
		return st, fmt.Errorf("%w: daily_total 过大", ErrInvalid)
	}
	st.Sched = st.Sched.Normalized()
	raw, err := json.Marshal(st)
	if err != nil {
		return st, err
	}
	_, err = s.db.Exec(`INSERT INTO meta(key, value) VALUES ('settings', ?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value`, string(raw))
	return st, err
}

// Sentence 一个来源句子。
type Sentence struct {
	ID          int64  `json:"id"`
	Text        string `json:"text"`
	Translation string `json:"translation,omitempty"`
	Source      string `json:"source,omitempty"`
	CreatedAt   string `json:"created_at"`
}

// SentenceInput 写入时的句子输入。
type SentenceInput struct {
	Text        string `json:"text"`
	Translation string `json:"translation,omitempty"`
	Source      string `json:"source,omitempty"`
}

// Example 词条的一条例句。
type Example struct {
	ID          int64  `json:"id"`
	ItemID      int64  `json:"item_id"`
	SentenceID  int64  `json:"sentence_id"`
	Text        string `json:"text"`
	Translation string `json:"translation,omitempty"`
	Source      string `json:"source,omitempty"`
	Match       string `json:"match,omitempty"` // 表达在这句里的实际形式（与 expression 不同时才有）
}

// Item 一个词条（单词 / 搭配 / 句式）。
type Item struct {
	ID            int64        `json:"id"`
	Language      string       `json:"language"`
	Type          string       `json:"type"`
	Expression    string       `json:"expression"`
	Meaning       string       `json:"meaning"`
	IPA           string       `json:"ipa,omitempty"`
	Note          string       `json:"note,omitempty"`
	Tags          string       `json:"tags,omitempty"`
	Status        sched.Status `json:"status"`
	Ease          float64      `json:"ease"`
	Interval      int          `json:"interval"`
	Repetitions   int          `json:"repetitions"`
	Lapses        int          `json:"lapses"`
	Due           string       `json:"due,omitempty"`
	LastReviewed  string       `json:"last_reviewed,omitempty"`
	ReviewCount   int          `json:"review_count"`
	Sentence      *Sentence    `json:"sentence,omitempty"`
	Examples      []Example    `json:"examples,omitempty"`
	CreatedAt     string       `json:"created_at"`
	UpdatedAt     string       `json:"updated_at"`
	SentenceMatch string       `json:"sentence_match,omitempty"`
	AgainToday    bool         `json:"again_today"`
	RemainToday   int          `json:"remain_today"`
}

// State 返回词条的排程状态。
func (it *Item) State() sched.State {
	return sched.State{Status: it.Status, Ease: it.Ease, Interval: it.Interval, Repetitions: it.Repetitions, Lapses: it.Lapses}
}

// ItemInput 写入时的词条输入。
type ItemInput struct {
	Language   string `json:"language,omitempty"`
	Type       string `json:"type"`
	Expression string `json:"expression"`
	Meaning    string `json:"meaning"`
	IPA        string `json:"ipa,omitempty"`
	Note       string `json:"note,omitempty"`
	Tags       string `json:"tags,omitempty"`
	Match      string `json:"match,omitempty"` // 句中实际形式；校验与高亮都以它为准
	Force      bool   `json:"force,omitempty"` // 有把握时跳过"取自原句"校验
}

// SentencePack 一句话，以及**从这句话里**提取的词条。
type SentencePack struct {
	Text        string      `json:"text"`
	Translation string      `json:"translation,omitempty"`
	Source      string      `json:"source,omitempty"`
	Items       []ItemInput `json:"items"`
}

// Payload add 命令 / API 的输入：一个或多个"句子 + 从该句提取的词条"。
//
//	{"sentences": [{"text": "...", "translation": "...", "items": [{"type": "word", "expression": "...", "meaning": "..."}]}]}
type Payload struct {
	Sentences []SentencePack `json:"sentences"`
}

// AddResult add 的结果。
type AddResult struct {
	SentenceID int64      `json:"sentence_id"`
	Warnings   []string   `json:"warnings,omitempty"`
	Forced     []string   `json:"forced,omitempty"` // 跳过校验直接写入的表达
	Added      []string   `json:"added"`
	Merged     []string   `json:"merged"`
	Items      []Item     `json:"items"`
	Entries    []AddEntry `json:"entries"` // 按输入顺序
}

// AddEntry 单条写入结果。
type AddEntry struct {
	ID         int64  `json:"id"`
	Expression string `json:"expression"`
	Type       string `json:"type"`
	Meaning    string `json:"meaning"`
	Action     string `json:"action"` // added | merged
}

// nullableID 把 0 变成 NULL（外键列不能写 0）。
func nullableID(id int64) any {
	if id == 0 {
		return nil
	}
	return id
}

// Normalize 把表达式变成去重用的标准形式。
func Normalize(expr string) string {
	e := strings.Map(func(r rune) rune {
		switch r {
		case '’', '‘':
			return '\''
		case '“', '”':
			return '"'
		}
		return r
	}, expr)
	e = strings.ToLower(e)
	e = strings.Join(strings.Fields(e), " ")
	return strings.Trim(e, " \t.,;:!?()[]{}<>\"'`-–—")
}

// NormalizeType 把各种写法归一到 word / phrase / pattern。
func NormalizeType(t string) string {
	t = strings.ToLower(strings.TrimSpace(t))
	switch {
	case strings.Contains(t, "句"), strings.Contains(t, "pattern"), strings.Contains(t, "structure"), strings.Contains(t, "grammar"):
		return "pattern"
	case strings.Contains(t, "搭配"), strings.Contains(t, "短语"), strings.Contains(t, "习语"),
		strings.Contains(t, "phrase"), strings.Contains(t, "collocation"), strings.Contains(t, "idiom"), strings.Contains(t, "chunk"):
		return "phrase"
	default:
		return "word"
	}
}

const itemCols = `i.id, i.language, i.type, i.expression, i.meaning, i.ipa, i.note, i.tags,
	i.status, i.ease, i.interval, i.repetitions, i.lapses, i.due, i.last_reviewed, i.review_count,
	i.created_at, i.updated_at,
	s.id, s.text, s.translation, s.source, s.created_at,
	em.match, i.again_today, i.remain_today`

const itemFrom = ` FROM items i LEFT JOIN sentences s ON s.id = i.sentence_id
	LEFT JOIN examples em ON em.item_id = i.id AND em.sentence_id = i.sentence_id `

func scanItem(row interface{ Scan(dest ...any) error }) (*Item, error) {
	var it Item
	var sid sql.NullInt64
	var stext, strans, ssrc, screated, smatch sql.NullString
	var again, remain int
	err := row.Scan(
		&it.ID, &it.Language, &it.Type, &it.Expression, &it.Meaning, &it.IPA, &it.Note, &it.Tags,
		&it.Status, &it.Ease, &it.Interval, &it.Repetitions, &it.Lapses, &it.Due, &it.LastReviewed, &it.ReviewCount,
		&it.CreatedAt, &it.UpdatedAt,
		&sid, &stext, &strans, &ssrc, &screated, &smatch, &again, &remain,
	)
	if err != nil {
		return nil, err
	}
	it.AgainToday, it.RemainToday = again != 0, remain
	if sid.Valid {
		it.Sentence = &Sentence{ID: sid.Int64, Text: stext.String, Translation: strans.String, Source: ssrc.String, CreatedAt: screated.String}
		it.SentenceMatch = smatch.String
	}
	return &it, nil
}

func queryItems(q queryer, where string, args ...any) ([]Item, error) {
	rows, err := q.Query(`SELECT `+itemCols+itemFrom+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []Item{}
	for rows.Next() {
		it, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, *it)
	}
	return items, rows.Err()
}

func (s *Store) queryItems(where string, args ...any) ([]Item, error) {
	return queryItems(s.db, where, args...)
}

func (s *Store) examples(ids []int64) ([]Example, error) {
	out := []Example{}
	if len(ids) == 0 {
		return out, nil
	}
	ph := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := s.db.Query(`SELECT e.id, e.item_id, e.sentence_id, s.text, s.translation, s.source, e.match
		FROM examples e JOIN sentences s ON s.id = e.sentence_id
		WHERE e.item_id IN (`+ph+`) ORDER BY e.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var e Example
		var src, match sql.NullString
		if err := rows.Scan(&e.ID, &e.ItemID, &e.SentenceID, &e.Text, &e.Translation, &src, &match); err != nil {
			return nil, err
		}
		e.Match = match.String
		e.Source = src.String
		out = append(out, e)
	}
	return out, rows.Err()
}

func insertSentenceTx(tx *sql.Tx, in SentenceInput, now string) (int64, error) {
	text := strings.TrimSpace(in.Text)
	if text == "" {
		return 0, nil
	}
	var id int64
	err := tx.QueryRow(`SELECT id FROM sentences WHERE text=?`, text).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		res, err := tx.Exec(`INSERT INTO sentences(text, translation, source, created_at) VALUES (?,?,?,?)`,
			text, strings.TrimSpace(in.Translation), strings.TrimSpace(in.Source), now)
		if err != nil {
			return 0, err
		}
		return res.LastInsertId()
	}
	if err != nil {
		return 0, err
	}
	if t := strings.TrimSpace(in.Translation); t != "" {
		if _, err := tx.Exec(`UPDATE sentences SET translation=? WHERE id=? AND translation=''`, t, id); err != nil {
			return 0, err
		}
	}
	if src := strings.TrimSpace(in.Source); src != "" {
		if _, err := tx.Exec(`UPDATE sentences SET source=? WHERE id=? AND source=''`, src, id); err != nil {
			return 0, err
		}
	}
	return id, nil
}

// linkExample 把句子挂到词条上；给了 match（句中实际形式）且尚未记录时写入。
func linkExample(tx *sql.Tx, itemID, sentID int64, match, now string) error {
	if _, err := tx.Exec(`INSERT OR IGNORE INTO examples(item_id, sentence_id, created_at, match) VALUES (?,?,?,?)`, itemID, sentID, now, match); err != nil {
		return err
	}
	if match != "" {
		if _, err := tx.Exec(`UPDATE examples SET match=? WHERE item_id=? AND sentence_id=? AND match=''`, match, itemID, sentID); err != nil {
			return err
		}
	}
	return nil
}

// AddPayload 写入一句或多句话，以及各自提取出的词条。已存在的词条会被合并（补充释义、追加例句）。
func (s *Store) AddPayload(p Payload, cfg sched.Config) (*AddResult, error) {
	res := &AddResult{Added: []string{}, Merged: []string{}, Items: []Item{}, Entries: []AddEntry{}}
	total := 0
	for _, pk := range p.Sentences {
		total += len(pk.Items)
	}
	if total == 0 {
		return res, nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	now := s.now().Format(time.RFC3339)
	ids := []int64{}
	for _, pk := range p.Sentences {
		sentID, err := insertSentenceTx(tx, SentenceInput{Text: pk.Text, Translation: pk.Translation, Source: pk.Source}, now)
		if err != nil {
			return nil, err
		}
		if res.SentenceID == 0 {
			res.SentenceID = sentID
		}
		for _, in := range pk.Items {
			expr := strings.TrimSpace(in.Expression)
			if expr == "" {
				continue
			}
			lang := strings.ToLower(strings.TrimSpace(in.Language))
			if lang == "" {
				lang = "en"
			}
			typ := NormalizeType(in.Type)
			norm := Normalize(expr)
			if norm == "" {
				continue
			}
			existing, err := queryItems(tx, `WHERE i.language=? AND i.normalized=?`, lang, norm)
			if err != nil {
				return nil, err
			}
			if len(existing) == 0 {
				st := cfg.NewState()
				r, err := tx.Exec(`INSERT INTO items(language, type, expression, normalized, meaning, ipa, note, tags,
					status, ease, interval, repetitions, lapses, due, last_reviewed, review_count, sentence_id, created_at, updated_at)
					VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
					lang, typ, expr, norm, strings.TrimSpace(in.Meaning), strings.TrimSpace(in.IPA), strings.TrimSpace(in.Note), strings.TrimSpace(in.Tags),
					string(st.Status), st.Ease, st.Interval, st.Repetitions, st.Lapses, "", "", 0, nullableID(sentID), now, now)
				if err != nil {
					return nil, err
				}
				id, _ := r.LastInsertId()
				if sentID > 0 {
					if err := linkExample(tx, id, sentID, in.Match, now); err != nil {
						return nil, err
					}
				}
				ids = append(ids, id)
				res.Added = append(res.Added, expr)
				res.Entries = append(res.Entries, AddEntry{ID: id, Expression: expr, Type: typ, Meaning: strings.TrimSpace(in.Meaning), Action: "added"})
				continue
			}
			it := existing[0]
			sets := []string{"updated_at=?"}
			args := []any{now}
			if (strings.TrimSpace(it.Meaning) == "" || it.Meaning == MasteredPlaceholder) && strings.TrimSpace(in.Meaning) != "" {
				sets = append(sets, "meaning=?")
				args = append(args, strings.TrimSpace(in.Meaning))
			}
			if it.IPA == "" && strings.TrimSpace(in.IPA) != "" {
				sets = append(sets, "ipa=?")
				args = append(args, strings.TrimSpace(in.IPA))
			}
			if it.Tags == "" && strings.TrimSpace(in.Tags) != "" {
				sets = append(sets, "tags=?")
				args = append(args, strings.TrimSpace(in.Tags))
			}
			if n := strings.TrimSpace(in.Note); n != "" && !strings.Contains(it.Note, n) {
				note := it.Note
				if note != "" {
					note += "\n"
				}
				note += n
				sets = append(sets, "note=?")
				args = append(args, note)
			}
			if it.Sentence == nil && sentID > 0 {
				sets = append(sets, "sentence_id=?")
				args = append(args, sentID)
			}
			args = append(args, it.ID)
			if _, err := tx.Exec(`UPDATE items SET `+strings.Join(sets, ", ")+` WHERE id=?`, args...); err != nil {
				return nil, err
			}
			if sentID > 0 {
				if err := linkExample(tx, it.ID, sentID, in.Match, now); err != nil {
					return nil, err
				}
			}
			ids = append(ids, it.ID)
			res.Merged = append(res.Merged, expr)
			res.Entries = append(res.Entries, AddEntry{ID: it.ID, Expression: it.Expression, Type: it.Type, Meaning: it.Meaning, Action: "merged"})
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	for _, id := range ids {
		it, err := s.GetItem(id)
		if err == nil {
			res.Items = append(res.Items, *it)
		}
	}
	return res, nil
}

// ExtractedFrom 判断 expression 能否在原句里找到，用于校验"词条确实取自这句话"。
// 宽容处理：大小写、弯引号、词尾变形（词干前缀匹配）、句式里的 ... 与 sb/sth 占位。
func ExtractedFrom(sentence, expression string) bool {
	sentence = prose(sentence)
	for _, f := range fragments(expression) {
		if f == "" {
			continue
		}
		if !wordsFound(sentence, f) {
			return false
		}
	}
	return len(fragments(expression)) > 0
}

// NotExtracted 返回 expression 中在原句里找不到的片段（空表示全部找到）。
func NotExtracted(sentence, expression string) []string {
	sentence = prose(sentence)
	var miss []string
	for _, f := range fragments(expression) {
		if f != "" && !wordsFound(sentence, f) {
			miss = append(miss, f)
		}
	}
	return miss
}

// fragments 把表达按 ... 和 sb/sth 占位切成需要分别匹配的片段。
func fragments(expression string) []string {
	expression = strings.Join(strings.Fields(expression), " ")
	seps := []string{"...", "…", "sb/sth", "someone", "something", "sb", "sth"}
	rest := strings.ToLower(expression)
	var frags []string
	for {
		lowest, best := -1, ""
		for _, sep := range seps {
			if i := strings.Index(rest, sep); i >= 0 && (lowest < 0 || i < lowest) {
				lowest, best = i, sep
			}
		}
		if lowest < 0 {
			break
		}
		frags = append(frags, rest[:lowest])
		rest = rest[lowest+len(best):]
	}
	frags = append(frags, rest)
	out := frags[:0]
	for _, f := range frags {
		f = strings.Trim(f, " \t.,;:!?\"'()[]-–—~")
		if f != "" {
			out = append(out, f)
		}
	}
	return out
}

// functionWords 变形不规则的虚词：句中形式可能与表达不同，视为匹配。
var functionWords = map[string]bool{
	"be": true, "am": true, "is": true, "are": true, "was": true, "were": true, "been": true, "being": true,
	"do": true, "does": true, "did": true, "done": true, "have": true, "has": true, "had": true,
	"will": true, "would": true, "shall": true, "should": true, "can": true, "could": true, "may": true, "might": true, "must": true,
}

// wordsFound 片段里每个词都要能在句中找到（允许词尾变形：按词干前缀匹配）。
func wordsFound(sentence, frag string) bool {
	for _, w := range strings.Fields(frag) {
		if functionWords[w] || strings.Contains(sentence, w) {
			continue
		}
		matched := false
		for cut := 1; cut <= 3 && len(w)-cut >= 3; cut++ {
			if strings.Contains(sentence, w[:len(w)-cut]) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

// prose 把句子做成用于匹配的宽松形式。
func prose(s string) string {
	s = strings.Map(func(r rune) rune {
		switch r {
		case '’', '‘':
			return '\''
		case '“', '”':
			return '"'
		}
		return r
	}, s)
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

// DeleteExample 删除词条的一条例句；若它是词条的主例句则顺延到下一条；
// 这句话不再被任何词条引用时一并删除。
func (s *Store) DeleteExample(itemID, sentenceID int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM examples WHERE item_id=? AND sentence_id=?`, itemID, sentenceID); err != nil {
		return err
	}
	var primary sql.NullInt64
	if err := tx.QueryRow(`SELECT sentence_id FROM items WHERE id=?`, itemID).Scan(&primary); err != nil {
		if err == sql.ErrNoRows {
			return fmt.Errorf("%w: 词条 #%d 不存在", ErrNotFound, itemID)
		}
		return err
	}
	if primary.Valid && primary.Int64 == sentenceID {
		var next sql.NullInt64
		_ = tx.QueryRow(`SELECT MIN(sentence_id) FROM examples WHERE item_id=?`, itemID).Scan(&next)
		if _, err := tx.Exec(`UPDATE items SET sentence_id=?, updated_at=? WHERE id=?`, next, s.now().Format(time.RFC3339), itemID); err != nil {
			return err
		}
	}
	var refs int
	if err := tx.QueryRow(`SELECT (SELECT COUNT(*) FROM examples WHERE sentence_id=?) + (SELECT COUNT(*) FROM items WHERE sentence_id=?)`, sentenceID, sentenceID).Scan(&refs); err != nil {
		return err
	}
	if refs == 0 {
		if _, err := tx.Exec(`DELETE FROM sentences WHERE id=?`, sentenceID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// DeleteExampleByID 按 examples 行 id 删除例句，返回所属词条 id。
func (s *Store) DeleteExampleByID(id int64) (int64, error) {
	var itemID, sentID int64
	if err := s.db.QueryRow(`SELECT item_id, sentence_id FROM examples WHERE id=?`, id).Scan(&itemID, &sentID); err != nil {
		if err == sql.ErrNoRows {
			return 0, fmt.Errorf("%w: 例句 #%d 不存在", ErrNotFound, id)
		}
		return 0, err
	}
	return itemID, s.DeleteExample(itemID, sentID)
}

// ItemFilter 列表过滤条件。
type ItemFilter struct {
	Q      string
	Type   string
	Status string // new | learning | mastered | due（今天到期，含逾期；学习日以服务端为准）
	Sort   string // updated | created | due | expression | ease | interval
	Limit  int
	Offset int
}

// GetItem 读取词条（含例句）。
func (s *Store) GetItem(id int64) (*Item, error) {
	items, err := s.queryItems(`WHERE i.id=?`, id)
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, ErrNotFound
	}
	it := items[0]
	it.Examples, err = s.examples([]int64{id})
	if err != nil {
		return nil, err
	}
	return &it, nil
}

// GetItemByExpression 按语言与表达式查找。
func (s *Store) GetItemByExpression(lang, expr string) (*Item, error) {
	if lang == "" {
		lang = "en"
	}
	items, err := s.queryItems(`WHERE i.language=? AND i.normalized=?`, lang, Normalize(expr))
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, ErrNotFound
	}
	it := items[0]
	it.Examples, err = s.examples([]int64{it.ID})
	if err != nil {
		return nil, err
	}
	return &it, nil
}

// ListItems 按条件列出词条，返回列表与总数。
func (s *Store) ListItems(f ItemFilter) ([]Item, int, error) {
	where := []string{"1=1"}
	args := []any{}
	if q := strings.TrimSpace(f.Q); q != "" {
		where = append(where, `(i.expression LIKE ? OR i.meaning LIKE ? OR i.note LIKE ? OR i.tags LIKE ?)`)
		like := "%" + q + "%"
		args = append(args, like, like, like, like)
	}
	if f.Type != "" && f.Type != "all" {
		where = append(where, `i.type=?`)
		args = append(args, f.Type)
	}
	switch {
	case f.Status == "" || f.Status == "all":
	case f.Status == "due": // 和首页的"待复习"同一个口径
		where = append(where, `i.status='learning' AND i.due<>'' AND i.due<=?`)
		args = append(args, s.Today())
	default:
		where = append(where, `i.status=?`)
		args = append(args, f.Status)
	}
	w := " WHERE " + strings.Join(where, " AND ")
	var total int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM items i`+w, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	order := map[string]string{
		"updated":    `i.updated_at DESC, i.id DESC`,
		"created":    `i.created_at DESC, i.id DESC`,
		"due":        `CASE WHEN i.due='' THEN 1 ELSE 0 END, i.due ASC, i.id ASC`,
		"expression": `i.expression COLLATE NOCASE ASC`,
		"ease":       `i.ease ASC, i.id ASC`,
		"interval":   `i.interval DESC, i.id ASC`,
	}[f.Sort]
	if order == "" {
		order = `i.updated_at DESC, i.id DESC`
	}
	if f.Limit <= 0 || f.Limit > 1000 {
		f.Limit = 200
	}
	args = append(args, f.Limit, f.Offset)
	items, err := s.queryItems(w+` ORDER BY `+order+` LIMIT ? OFFSET ?`, args...)
	return items, total, err
}

// Latest 最近收录的词条。
func (s *Store) Latest(n int) ([]Item, error) {
	if n <= 0 {
		n = 6
	}
	return s.queryItems(`ORDER BY i.created_at DESC, i.id DESC LIMIT ?`, n)
}

// Sentences 列出句子。
func (s *Store) Sentences(limit, offset int) ([]Sentence, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.db.Query(`SELECT id, text, translation, source, created_at FROM sentences ORDER BY id DESC LIMIT ? OFFSET ?`, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Sentence{}
	for rows.Next() {
		var sn Sentence
		var tr, src sql.NullString
		if err := rows.Scan(&sn.ID, &sn.Text, &tr, &src, &sn.CreatedAt); err != nil {
			return nil, err
		}
		sn.Translation, sn.Source = tr.String, src.String
		out = append(out, sn)
	}
	return out, rows.Err()
}

// UpdateItem 编辑词条的基本字段。
func (s *Store) UpdateItem(id int64, in ItemInput) (*Item, error) {
	cur, err := s.GetItem(id)
	if err != nil {
		return nil, err
	}
	expr := strings.TrimSpace(in.Expression)
	if expr == "" {
		expr = cur.Expression
	}
	lang := strings.TrimSpace(in.Language)
	if lang == "" {
		lang = cur.Language
	}
	norm := Normalize(expr)
	if norm == "" {
		return nil, fmt.Errorf("%w: expression 为空", ErrInvalid)
	}
	var other int64
	err = s.db.QueryRow(`SELECT id FROM items WHERE language=? AND normalized=? AND id<>?`, lang, norm, id).Scan(&other)
	if err == nil {
		return nil, fmt.Errorf("%w: 与已有词条 #%d 重复", ErrInvalid, other)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	_, err = s.db.Exec(`UPDATE items SET language=?, type=?, expression=?, normalized=?, meaning=?, ipa=?, note=?, tags=?, updated_at=?
		WHERE id=?`,
		lang, NormalizeType(in.Type), expr, norm,
		strings.TrimSpace(in.Meaning), strings.TrimSpace(in.IPA), strings.TrimSpace(in.Note), strings.TrimSpace(in.Tags),
		s.now().Format(time.RFC3339), id)
	if err != nil {
		return nil, err
	}
	return s.GetItem(id)
}

// DeleteItem 删除词条。
func (s *Store) DeleteItem(id int64) error {
	r, err := s.db.Exec(`DELETE FROM items WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetStatus 变更学习状态；从「已掌握」恢复为「学习中」时安排到今天复习。
func (s *Store) SetStatus(id int64, st sched.Status) (*Item, error) {
	switch st {
	case sched.StatusNew, sched.StatusLearning, sched.StatusMastered:
	default:
		return nil, fmt.Errorf("%w: 未知状态 %q", ErrInvalid, st)
	}
	now := s.now()
	_, err := s.db.Exec(`UPDATE items SET status=?, again_today=0, remain_today=0,
		due=CASE WHEN ?='learning' THEN CASE WHEN due='' THEN ? ELSE due END ELSE due END, updated_at=? WHERE id=?`,
		string(st), string(st), now.Format(sched.DateLayout), now.Format(time.RFC3339), id)
	if err != nil {
		return nil, err
	}
	return s.GetItem(id)
}

// ResetItem 重置学习进度。
func (s *Store) ResetItem(id int64, cfg sched.Config) (*Item, error) {
	st := cfg.NewState()
	_, err := s.db.Exec(`UPDATE items SET status=?, ease=?, interval=0, repetitions=0, lapses=0, due='', last_reviewed='', review_count=0, again_today=0, remain_today=0, updated_at=? WHERE id=?`,
		string(st.Status), st.Ease, s.now().Format(time.RFC3339), id)
	if err != nil {
		return nil, err
	}
	return s.GetItem(id)
}

// MakeDue 把词条安排到今天复习。
func (s *Store) MakeDue(id int64) (*Item, error) {
	_, err := s.db.Exec(`UPDATE items SET status='learning', due=?, updated_at=? WHERE id=?`,
		s.now().Format(sched.DateLayout), s.now().Format(time.RFC3339), id)
	if err != nil {
		return nil, err
	}
	return s.GetItem(id)
}

// MasteredPlaceholder 是自动创建的"已掌握"词条的占位释义，合并时会被真实释义覆盖。
const MasteredPlaceholder = "（已掌握：用户表示早已熟悉）"

// MarkMastered 把一个表达标记为已掌握；不存在则创建一个已掌握的词条，
// 这样以后 AI 再提交它也只会合并、不会变成新词（相当于"不要再记"）。
func (s *Store) MarkMastered(lang, expr string) (string, int64, error) {
	expr = strings.TrimSpace(expr)
	if expr == "" {
		return "", 0, fmt.Errorf("%w: 表达为空", ErrInvalid)
	}
	if lang == "" {
		lang = "en"
	}
	it, err := s.GetItemByExpression(lang, expr)
	if errors.Is(err, ErrNotFound) {
		now := s.now().Format(time.RFC3339)
		norm := Normalize(expr)
		if norm == "" {
			return "", 0, fmt.Errorf("%w: 表达为空", ErrInvalid)
		}
		r, err := s.db.Exec(`INSERT INTO items(language, type, expression, normalized, meaning, status, ease, interval, repetitions, lapses, due, last_reviewed, review_count, sentence_id, created_at, updated_at)
			VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,NULL,?,?)`,
			lang, "word", expr, norm, MasteredPlaceholder, string(sched.StatusMastered), 2.5, 0, 0, 0, "", "", 0, now, now)
		if err != nil {
			return "", 0, err
		}
		id, _ := r.LastInsertId()
		return "added", id, nil
	}
	if err != nil {
		return "", 0, err
	}
	if it.Status == sched.StatusMastered {
		return "already", it.ID, nil
	}
	if _, err := s.SetStatus(it.ID, sched.StatusMastered); err != nil {
		return "", 0, err
	}
	return "updated", it.ID, nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// DaysUntil due 距 base 的天数（日期字符串）。
func DaysUntil(due, base string) int {
	d, err1 := time.Parse(sched.DateLayout, due)
	b, err2 := time.Parse(sched.DateLayout, base)
	if err1 != nil || err2 != nil {
		return 0
	}
	return int(math.Round(d.Sub(b).Hours() / 24))
}
