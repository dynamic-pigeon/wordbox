package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"wordbox/internal/sched"
)

// PrefNote 一条在交互中形成的偏好备注（用户的原话或概括）。
type PrefNote struct {
	At   string `json:"at"`
	Text string `json:"text"`
}

// Preferences 用户偏好：由 AI 在对话中逐步形成，不写在 skill 文件里。
type Preferences struct {
	Onboarded      bool       `json:"onboarded"`        // 是否已经问过用户目标
	AutoRecord     bool       `json:"auto_record"`      // 翻译后自动记录
	Difficulty     string     `json:"difficulty"`       // 难度门槛，如 "B2（CET-6 / 考研 / 雅思 6.5+）"
	Goal           string     `json:"goal"`             // 学习目标，如 "雅思 7 分"
	MaxPerSentence int        `json:"max_per_sentence"` // 每句最多记录
	Focus          []string   `json:"focus"`            // 重点类型，按优先级排列：phrase / pattern / word
	Topics         []string   `json:"topics"`           // 感兴趣的话题
	Avoid          []string   `json:"avoid"`            // 不想记录的类别 / 话题
	Languages      []string   `json:"languages"`        // 目标语言
	Notes          []PrefNote `json:"notes"`            // 自由文本备注
	UpdatedAt      string     `json:"updated_at"`
}

// DefaultPreferences 默认偏好。
func DefaultPreferences() Preferences {
	return Preferences{
		AutoRecord:     true,
		Difficulty:     "B2（CET-6 / 考研 / 雅思 6.5+）",
		MaxPerSentence: 6,
		Focus:          []string{"phrase", "pattern", "word"},
		Topics:         []string{},
		Avoid:          []string{},
		Languages:      []string{"en"},
		Notes:          []PrefNote{},
	}
}

func cleanList(in []string, lower bool) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, s := range in {
		s = strings.TrimSpace(s)
		if lower {
			s = strings.ToLower(s)
		}
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

func (p *Preferences) normalize() {
	d := DefaultPreferences()
	if p.Difficulty == "" {
		p.Difficulty = d.Difficulty
	}
	if p.MaxPerSentence <= 0 {
		p.MaxPerSentence = d.MaxPerSentence
	}
	if p.MaxPerSentence > 20 {
		p.MaxPerSentence = 20
	}
	p.Focus = cleanList(p.Focus, true)
	if len(p.Focus) == 0 {
		p.Focus = d.Focus
	}
	p.Languages = cleanList(p.Languages, true)
	if len(p.Languages) == 0 {
		p.Languages = d.Languages
	}
	p.Topics = cleanList(p.Topics, false)
	p.Avoid = cleanList(p.Avoid, false)
	if p.Notes == nil {
		p.Notes = []PrefNote{}
	}
}

// GetPreferences 读取偏好（缺失字段用默认值补齐）。
func (s *Store) GetPreferences() (Preferences, error) {
	p := DefaultPreferences()
	var raw string
	err := s.db.QueryRow(`SELECT value FROM meta WHERE key='preferences'`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return p, nil
	}
	if err != nil {
		return p, err
	}
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return DefaultPreferences(), nil
	}
	p.normalize()
	return p, nil
}

// SavePreferences 保存偏好。
func (s *Store) SavePreferences(p Preferences) (Preferences, error) {
	p.normalize()
	p.UpdatedAt = s.now().Format(time.RFC3339)
	raw, err := json.Marshal(p)
	if err != nil {
		return p, err
	}
	_, err = s.db.Exec(`INSERT INTO meta(key, value) VALUES ('preferences', ?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value`, string(raw))
	return p, err
}

// AddPrefNote 追加一条备注；完全相同的文本不重复。
func (s *Store) AddPrefNote(text string) (Preferences, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return s.GetPreferences()
	}
	p, err := s.GetPreferences()
	if err != nil {
		return p, err
	}
	for _, n := range p.Notes {
		if n.Text == text {
			return p, nil
		}
	}
	p.Notes = append(p.Notes, PrefNote{At: s.now().Format("2006-01-02 15:04"), Text: text})
	if len(p.Notes) > 200 {
		p.Notes = p.Notes[len(p.Notes)-200:]
	}
	return s.SavePreferences(p)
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
