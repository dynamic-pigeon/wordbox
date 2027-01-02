package store

import (
	"database/sql"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"strconv"
	"strings"
	"time"

	"wordbox/internal/sched"
)

// AddDays 在 YYYY-MM-DD 上加减天数。
func AddDays(date string, n int) string {
	t, err := time.ParseInLocation(sched.DateLayout, date, time.Local)
	if err != nil {
		return date
	}
	return t.AddDate(0, 0, n).Format(sched.DateLayout)
}

func dayOf(ts string) string {
	if len(ts) >= 10 {
		return ts[:10]
	}
	return ts
}

// firstPress 每个词每个学习日的第一次评价；同一学习日里之后的记录都是当天再练的重复按键。
// 复习记录、复习次数、每日统计都只算第一次评价——这个口径统一从这里取，别处不要再手写。
const firstPress = `SELECT MIN(id) FROM review_log WHERE day<>'' GROUP BY day, item_id`

// SessionItem 队列里的一张卡。
type SessionItem struct {
	Item
	Kind    string        `json:"kind"`  // review | new
	First   bool          `json:"first"` // 今天第一次出现
	Preview sched.Preview `json:"preview"`
}

// LastLog 最近一次评价（供撤销）。
type LastLog struct {
	ID     int64       `json:"id"`
	ItemID int64       `json:"item_id"`
	Grade  sched.Grade `json:"grade"`
}

// Session 今日队列：先复习、后新词。
type Session struct {
	Today   string         `json:"today"`
	Reviews int            `json:"reviews"`
	New     int            `json:"new"`
	Items   []SessionItem  `json:"items"`
	Done    int            `json:"done"` // 今天已完成的词条数
	Grades  map[string]int `json:"grades"`
	LastLog *LastLog       `json:"last_log,omitempty"`
}

func (s *Store) Session(st Settings, today string) (*Session, error) {
	cfg := st.Sched
	now := s.now()
	sess := &Session{Today: today, Items: []SessionItem{}, Grades: map[string]int{"know": 0, "fuzzy": 0, "unknown": 0}}
	if err := s.ensureSwept(today); err != nil {
		return nil, err
	}
	if err := s.resetStaleAgain(today); err != nil {
		return nil, err
	}
	var err error
	// 认识 / 模糊 / 不认识按"每个词今天第一次评价"计数，再练时的重复按键不算
	if sess.Grades, err = groupBy(s.db, `SELECT r.grade, COUNT(*) FROM review_log r
		WHERE r.day=? AND r.id IN (`+firstPress+`)
		GROUP BY r.grade`, today); err != nil {
		return nil, err
	}
	for _, g := range []string{"know", "fuzzy", "unknown"} {
		if _, ok := sess.Grades[g]; !ok {
			sess.Grades[g] = 0
		}
	}
	if row := s.db.QueryRow(`SELECT `+logCols+` FROM review_log WHERE day=? ORDER BY id DESC LIMIT 1`, today); row != nil {
		if l, err := scanLog(row); err == nil {
			sess.LastLog = &LastLog{ID: l.ID, ItemID: l.ItemID, Grade: l.Grade}
		}
	}
	reviewed, newLearned, err := s.reviewedToday(today)
	if err != nil {
		return nil, err
	}
	if err := s.count(&sess.Done, `SELECT COUNT(DISTINCT item_id) FROM review_log WHERE day=?
		AND item_id NOT IN (SELECT id FROM items WHERE again_today=1)`, today); err != nil {
		return nil, err
	}

	relearn, err := s.queryItems(`WHERE i.status='learning' AND i.again_today=1 ORDER BY i.last_reviewed ASC, i.id ASC`)
	if err != nil {
		return nil, err
	}
	due, err := s.queryItems(`WHERE i.status='learning' AND i.due<>'' AND i.due<=? AND i.again_today=0
		AND i.id NOT IN (SELECT item_id FROM review_log WHERE day=?) ORDER BY i.due ASC, i.id ASC`, today, today)
	if err != nil {
		return nil, err
	}
	budget := -1
	if st.DailyTotal > 0 {
		budget = max(0, st.DailyTotal-len(reviewed))
	}
	if st.DailyReview > 0 && len(due) > st.DailyReview {
		due = due[:st.DailyReview]
	}
	if budget >= 0 && len(due) > budget {
		due = due[:budget]
	}
	if budget >= 0 {
		budget -= len(due)
	}
	for _, it := range append(append([]Item{}, relearn...), due...) {
		sess.Items = append(sess.Items, SessionItem{Item: it, Kind: "review", First: !reviewed[it.ID], Preview: PreviewFor(cfg, it, now, today)})
	}
	sess.Reviews = len(sess.Items)

	n := st.DailyNew - newLearned
	if budget >= 0 && n > budget {
		n = budget
	}
	if n > 0 {
		fresh, err := s.queryItems(`WHERE i.status='new' ORDER BY i.created_at ASC, i.id ASC LIMIT ?`, n)
		if err != nil {
			return nil, err
		}
		sess.New = len(fresh)
		for _, it := range fresh {
			sess.Items = append(sess.Items, SessionItem{Item: it, Kind: "new", First: true, Preview: PreviewFor(cfg, it, now, today)})
		}
	}
	// 每个词从全部例句里随机挑一句显示；没有例句记录的保留主例句
	ids := make([]int64, len(sess.Items))
	for i, si := range sess.Items {
		ids[i] = si.ID
	}
	picks, err := s.pickExamples(ids)
	if err != nil {
		return nil, err
	}
	for i := range sess.Items {
		if ex, ok := picks[sess.Items[i].ID]; ok {
			sess.Items[i].Sentence = &ex.Sentence
			sess.Items[i].SentenceMatch = ex.Match
		}
	}
	return sess, nil
}

// ShownExample 学习卡片上显示的那句例句：服务端从这个词的全部例句里随机挑的一句。
type ShownExample struct {
	Sentence
	Match string `json:"match,omitempty"`
}

// pickExamples 为每个词从它的全部例句里随机挑一句；没有例句的词不在结果里（调用方保留主例句）。
func (s *Store) pickExamples(ids []int64) (map[int64]ShownExample, error) {
	exs, err := s.examples(ids)
	if err != nil {
		return nil, err
	}
	byItem := map[int64][]Example{}
	for _, e := range exs {
		byItem[e.ItemID] = append(byItem[e.ItemID], e)
	}
	out := map[int64]ShownExample{}
	for id, list := range byItem {
		e := list[rand.IntN(len(list))]
		out[id] = ShownExample{Sentence: Sentence{ID: e.SentenceID, Text: e.Text, Translation: e.Translation, Source: e.Source}, Match: e.Match}
	}
	return out, nil
}

// RandomExample 再练时再抽一句，换个语境再考。没有例句返回 nil。
func (s *Store) RandomExample(itemID int64) (*ShownExample, error) {
	picks, err := s.pickExamples([]int64{itemID})
	if err != nil {
		return nil, err
	}
	if ex, ok := picks[itemID]; ok {
		return &ex, nil
	}
	return nil, nil
}

// OriginInterval 词条进入某个学习日时的长期间隔：那天第一次评价之前的 interval。
// 当天答错会把 interval 清零，所以要回到复习记录里取；那天没答过就取当前的 interval。
func (s *Store) OriginInterval(id int64, today string) (int, error) {
	var iv int
	err := s.db.QueryRow(`SELECT interval_before FROM review_log WHERE item_id=? AND day=? ORDER BY id LIMIT 1`, id, today).Scan(&iv)
	if errors.Is(err, sql.ErrNoRows) {
		it, err := s.GetItem(id)
		if err != nil {
			return 0, err
		}
		return it.Interval, nil
	}
	return iv, err
}

func (s *Store) reviewedToday(today string) (map[int64]bool, int, error) {
	rows, err := s.db.Query(`SELECT item_id, COUNT(*), MAX(status_before='new') FROM review_log
		WHERE day=? GROUP BY item_id`, today)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	ids := map[int64]bool{}
	newLearned := 0
	for rows.Next() {
		var id int64
		var n int
		var wasNew bool
		if err := rows.Scan(&id, &n, &wasNew); err != nil {
			return nil, 0, err
		}
		ids[id] = true
		if wasNew {
			newLearned++
		}
	}
	return ids, newLearned, rows.Err()
}

// PreviewFor 按钮下的小字：下次出现的时间；当天还会来的写"今天再练"。
func PreviewFor(cfg sched.Config, it Item, now time.Time, today string) sched.Preview {
	if it.AgainToday {
		p := sched.Preview{Know: "今天再练", Fuzzy: "今天再练", Unknown: "今天再练"}
		if it.RemainToday <= 1 {
			p.Know = sched.IntervalLabel(DaysUntil(it.Due, today))
		}
		return p
	}
	return cfg.Preview(it.State(), now)
}

// resetStaleAgain 清掉不是本学习日留下的"当天再练"标记：学习日起点之后没再答过的词不再要求今天出现。
func (s *Store) resetStaleAgain(today string) error {
	start := sched.DayStart(today, time.Local).Format(time.RFC3339)
	_, err := s.db.Exec(`UPDATE items SET again_today=0, remain_today=0 WHERE again_today=1 AND last_reviewed<?`, start)
	return err
}

// sweepBefore 删除 today 之前的每个学习日里，同一个词第一次评价之后的记录（当天再练的重复按键）。
// 这些记录只在当天用于再练与撤销；每个词每天保留第一次评价那一条作为复习记录。
func (s *Store) sweepBefore(today string) error {
	_, err := s.db.Exec(`DELETE FROM review_log WHERE day<>'' AND day<? AND id NOT IN (`+firstPress+`)`, today)
	return err
}

// ensureSwept 每个学习日清理一次（进程启动、以及跨过凌晨 4 点后的第一次请求）。
func (s *Store) ensureSwept(today string) error {
	s.sweepMu.Lock()
	defer s.sweepMu.Unlock()
	if s.swept == today {
		return nil
	}
	if err := s.sweepBefore(today); err != nil {
		return err
	}
	s.swept = today
	return nil
}

// ReviewLog 一条复习记录。
type ReviewLog struct {
	ID           int64       `json:"id"`
	ItemID       int64       `json:"item_id"`
	Day          string      `json:"day"` // 学习日（凌晨 4 点前算前一天）
	Grade        sched.Grade `json:"grade"`
	Before       sched.State `json:"before"`
	After        sched.State `json:"after"`
	DueBefore    string      `json:"due_before"`
	DueAfter     string      `json:"due_after"`
	ReviewedAt   string      `json:"reviewed_at"`
	AgainBefore  int         `json:"again_before"`
	RemainBefore int         `json:"remain_before"`
	AgainAfter   int         `json:"again_after"`
	RemainAfter  int         `json:"remain_after"`
}

// review_log 的列（不含自增的 id）。查询（SELECT 的列表、scanLog 的目标）和插入（insertLog 的列与值）
// 都从这一份生成；要调整顺序只改这里。
var logColumns = []string{
	"item_id", "day", "grade",
	"ease_before", "interval_before", "reps_before", "lapses_before", "status_before", "due_before",
	"ease_after", "interval_after", "reps_after", "lapses_after", "status_after", "due_after",
	"reviewed_at", "again_before", "remain_before", "again_after", "remain_after",
}

// logCols 查询用的列清单（带 id）。
var logCols = "id, " + strings.Join(logColumns, ", ")

// logField 一列在 Go 这边的落点：查询写到 ptr，插入取 val。
type logField struct {
	ptr, val any
}

// logFields 把一条记录的每个字段和它的列名对上，按 logColumns 的顺序返回。查询和插入共用，
// 保证两边对同一列的理解一致。
func logFields(l *ReviewLog) []logField {
	byName := map[string]logField{
		"item_id":         {&l.ItemID, l.ItemID},
		"day":             {&l.Day, l.Day},
		"grade":           {&l.Grade, string(l.Grade)},
		"ease_before":     {&l.Before.Ease, l.Before.Ease},
		"interval_before": {&l.Before.Interval, l.Before.Interval},
		"reps_before":     {&l.Before.Repetitions, l.Before.Repetitions},
		"lapses_before":   {&l.Before.Lapses, l.Before.Lapses},
		"status_before":   {&l.Before.Status, string(l.Before.Status)},
		"due_before":      {&l.DueBefore, l.DueBefore},
		"ease_after":      {&l.After.Ease, l.After.Ease},
		"interval_after":  {&l.After.Interval, l.After.Interval},
		"reps_after":      {&l.After.Repetitions, l.After.Repetitions},
		"lapses_after":    {&l.After.Lapses, l.After.Lapses},
		"status_after":    {&l.After.Status, string(l.After.Status)},
		"due_after":       {&l.DueAfter, l.DueAfter},
		"reviewed_at":     {&l.ReviewedAt, l.ReviewedAt},
		"again_before":    {&l.AgainBefore, l.AgainBefore},
		"remain_before":   {&l.RemainBefore, l.RemainBefore},
		"again_after":     {&l.AgainAfter, l.AgainAfter},
		"remain_after":    {&l.RemainAfter, l.RemainAfter},
	}
	out := make([]logField, len(logColumns))
	for i, c := range logColumns {
		f, ok := byName[c]
		if !ok {
			panic("review_log 的列没有对应字段: " + c)
		}
		out[i] = f
	}
	return out
}

// 启动时自检：列清单里有一列没对上字段，包一加载就报错，而不是写错列之后才发现。
var _ = logFields(&ReviewLog{})

func scanLog(row interface{ Scan(dest ...any) error }) (*ReviewLog, error) {
	var l ReviewLog
	dest := []any{&l.ID}
	for _, f := range logFields(&l) {
		dest = append(dest, f.ptr)
	}
	if err := row.Scan(dest...); err != nil {
		return nil, err
	}
	return &l, nil
}

// insertLog 写入一条复习记录，返回 id。
func insertLog(q queryer, l *ReviewLog) (int64, error) {
	fields := logFields(l)
	args := make([]any, len(fields))
	for i, f := range fields {
		args[i] = f.val
	}
	r, err := q.Exec(`INSERT INTO review_log(`+strings.Join(logColumns, ",")+`) VALUES (`+strings.TrimSuffix(strings.Repeat("?,", len(fields)), ",")+`)`, args...)
	if err != nil {
		return 0, err
	}
	return r.LastInsertId()
}

// Review 记录一次评价。当天第一次出现决定长期间隔；再次出现只改当天状态。
// 复习记录按实际复习算：每个词每天只保留第一次评价（review_count 也只在这时 +1），
// 再练时的重复按键只用于当天的再练与撤销，跨天后由 sweepBefore 删除。
func (s *Store) Review(id int64, g sched.Grade, cfg sched.Config, now time.Time) (*Item, int64, error) {
	if !sched.ValidGrade(g) {
		return nil, 0, fmt.Errorf("%w: 未知评价 %q", ErrInvalid, g)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, 0, err
	}
	defer tx.Rollback()
	items, err := queryItems(tx, `WHERE i.id=?`, id)
	if err != nil {
		return nil, 0, err
	}
	if len(items) == 0 {
		return nil, 0, ErrNotFound
	}
	it := items[0]
	today := sched.DayOf(now)
	var seen int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM review_log WHERE item_id=? AND day=?`, id, today).Scan(&seen); err != nil {
		return nil, 0, err
	}

	before, after := it.State(), it.State()
	due := it.Due
	again, remain := it.AgainToday, it.RemainToday
	steps := cfg.Normalized().RelearnSteps
	if seen == 0 {
		after = cfg.Apply(before, g, now)
		switch g {
		case sched.GradeKnow:
			again, remain = false, 0
		case sched.GradeFuzzy:
			again, remain = true, 1
		default:
			again, remain = true, steps
		}
		due = cfg.Due(after, now)
		if again && due <= today {
			due = AddDays(today, 1)
		}
	} else {
		switch g {
		case sched.GradeKnow:
			remain = max(0, remain-1)
			again = remain > 0
		case sched.GradeFuzzy:
			remain = max(remain, 1)
			again = true
		default:
			remain = steps
			again = true
		}
	}
	ts := now.Format(time.RFC3339)
	// review_count 是实际复习次数：每个词每天只记第一次评价
	if _, err := tx.Exec(`UPDATE items SET status=?, ease=?, interval=?, repetitions=?, lapses=?, due=?, last_reviewed=?,
		review_count=review_count+?, again_today=?, remain_today=?, updated_at=? WHERE id=?`,
		string(after.Status), after.Ease, after.Interval, after.Repetitions, after.Lapses, due, ts, boolInt(seen == 0), boolInt(again), remain, ts, id); err != nil {
		return nil, 0, err
	}
	logID, err := insertLog(tx, &ReviewLog{ItemID: id, Day: today, Grade: g,
		Before: before, After: after, DueBefore: it.Due, DueAfter: due, ReviewedAt: ts,
		AgainBefore: boolInt(it.AgainToday), RemainBefore: it.RemainToday, AgainAfter: boolInt(again), RemainAfter: remain})
	if err != nil {
		return nil, 0, err
	}
	if err := tx.Commit(); err != nil {
		return nil, 0, err
	}
	updated, err := s.GetItem(id)
	if err != nil {
		return nil, 0, err
	}
	return updated, logID, nil
}

// MasterFromStudy 学习中标记已掌握，记一条日志以便计入今日进度、可撤销。
func (s *Store) MasterFromStudy(id int64, now time.Time) (*Item, int64, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, 0, err
	}
	defer tx.Rollback()
	items, err := queryItems(tx, `WHERE i.id=?`, id)
	if err != nil {
		return nil, 0, err
	}
	if len(items) == 0 {
		return nil, 0, ErrNotFound
	}
	it := items[0]
	if it.Status == sched.StatusMastered {
		return &it, 0, nil
	}
	before := it.State()
	after := before
	after.Status = sched.StatusMastered
	ts := now.Format(time.RFC3339)
	if _, err := tx.Exec(`UPDATE items SET status=?, again_today=0, remain_today=0, updated_at=? WHERE id=?`, string(after.Status), ts, id); err != nil {
		return nil, 0, err
	}
	logID, err := insertLog(tx, &ReviewLog{ItemID: id, Day: sched.DayOf(now), Grade: sched.GradeKnow,
		Before: before, After: after, DueBefore: it.Due, DueAfter: it.Due, ReviewedAt: ts,
		AgainBefore: boolInt(it.AgainToday), RemainBefore: it.RemainToday})
	if err != nil {
		return nil, 0, err
	}
	if err := tx.Commit(); err != nil {
		return nil, 0, err
	}
	updated, err := s.GetItem(id)
	return updated, logID, err
}

// Undo 撤销一次复习；logID 为 0 时撤销最近一次。
func (s *Store) Undo(logID int64) (*Item, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if logID == 0 {
		if err := tx.QueryRow(`SELECT MAX(id) FROM review_log`).Scan(&logID); err != nil {
			return nil, err
		}
	}
	var l *ReviewLog
	if row := tx.QueryRow(`SELECT `+logCols+` FROM review_log WHERE id=?`, logID); row != nil {
		l, err = scanLog(row)
	}
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	var prev string
	_ = tx.QueryRow(`SELECT MAX(reviewed_at) FROM review_log WHERE item_id=? AND id<?`, l.ItemID, logID).Scan(&prev)
	// 被撤销的是当天第一次评价（且不是"太熟了"的标记）时，实际复习次数才 -1
	var earlier int
	_ = tx.QueryRow(`SELECT COUNT(*) FROM review_log WHERE item_id=? AND day=? AND id<?`, l.ItemID, l.Day, logID).Scan(&earlier)
	if _, err := tx.Exec(`UPDATE items SET status=?, ease=?, interval=?, repetitions=?, lapses=?, due=?, last_reviewed=?,
		review_count=MAX(review_count-?, 0), again_today=?, remain_today=?, updated_at=? WHERE id=?`,
		string(l.Before.Status), l.Before.Ease, l.Before.Interval, l.Before.Repetitions, l.Before.Lapses, l.DueBefore, prev,
		boolInt(earlier == 0 && l.After.Status != sched.StatusMastered), l.AgainBefore, l.RemainBefore, s.now().Format(time.RFC3339), l.ItemID); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`DELETE FROM review_log WHERE id=?`, logID); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.GetItem(l.ItemID)
}

// Logs 词条的复习记录（新的在前）：按实际复习算，每个学习日只返回第一次评价那条；
// 当天再练的重复按键不算记录（跨天后会被删除）。
func (s *Store) Logs(itemID int64, limit int) ([]ReviewLog, error) {
	if limit <= 0 {
		limit = 50
	}
	_ = s.ensureSwept(s.Today())
	rows, err := s.db.Query(`SELECT `+logCols+` FROM review_log
		WHERE item_id=? AND id IN (`+firstPress+`)
		ORDER BY id DESC LIMIT ?`, itemID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ReviewLog{}
	for rows.Next() {
		l, err := scanLog(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *l)
	}
	return out, rows.Err()
}

// DayCount 某天的数量。
type DayCount struct {
	Date  string `json:"date"`
	Count int    `json:"count"`
}

// DayGrades 某天三档评价的数量。
type DayGrades struct {
	Date    string `json:"date"`
	Know    int    `json:"know"`
	Fuzzy   int    `json:"fuzzy"`
	Unknown int    `json:"unknown"`
}

// Dashboard 首页需要的数据。
type Dashboard struct {
	Today           string     `json:"today"`
	Total           int        `json:"total"`
	New             int        `json:"new"`
	Learning        int        `json:"learning"`
	Mastered        int        `json:"mastered"`
	DueToday        int        `json:"due_today"`
	DailyTotal      int        `json:"daily_total"`    // 0 = 不限
	LeftToday       int        `json:"left_today"`     // 剩余额度；不限时为 -1
	DistinctToday   int        `json:"distinct_today"` // 今天学过的词条数（去重）
	NewToday        int        `json:"new_today"`
	NewLearnedToday int        `json:"new_learned_today"`
	DoneToday       int        `json:"done_today"`
	Streak          int        `json:"streak"`
	ReviewedToday   bool       `json:"reviewed_today"`
	Queue           int        `json:"queue"`
	Forecast        []DayCount `json:"forecast"`
	Daily           []DayCount `json:"daily"`
}

func (s *Store) count(dst *int, q string, args ...any) error {
	return s.db.QueryRow(q, args...).Scan(dst)
}

func streak(m map[string]int, today string) int {
	n := 0
	day := today
	if m[day] == 0 {
		day = AddDays(day, -1)
	}
	for m[day] > 0 {
		n++
		day = AddDays(day, -1)
	}
	return n
}

// Dashboard 汇总首页数据。
func (s *Store) Dashboard(st Settings, today string) (*Dashboard, error) {
	d := &Dashboard{Today: today, DailyTotal: st.DailyTotal, LeftToday: -1, Forecast: []DayCount{}, Daily: []DayCount{}}
	q := func(dst *int, query string, args ...any) bool {
		return s.count(dst, query, args...) == nil
	}
	if !q(&d.Total, `SELECT COUNT(*) FROM items`) ||
		!q(&d.New, `SELECT COUNT(*) FROM items WHERE status='new'`) ||
		!q(&d.Learning, `SELECT COUNT(*) FROM items WHERE status='learning'`) ||
		!q(&d.Mastered, `SELECT COUNT(*) FROM items WHERE status='mastered'`) ||
		!q(&d.DueToday, `SELECT COUNT(*) FROM items WHERE status='learning' AND due<>'' AND due<=?`, today) ||
		!q(&d.NewLearnedToday, `SELECT COUNT(*) FROM review_log WHERE day=? AND status_before='new'`, today) ||
		!q(&d.DoneToday, `SELECT COUNT(DISTINCT item_id) FROM review_log WHERE day=?
			AND item_id NOT IN (SELECT id FROM items WHERE again_today=1)`, today) {
		return nil, fmt.Errorf("dashboard: 查询失败")
	}
	d.NewToday = max(0, st.DailyNew-d.NewLearnedToday)
	reviewed, _, err := s.reviewedToday(today)
	if err != nil {
		return nil, err
	}
	d.DistinctToday = len(reviewed)
	if st.DailyTotal > 0 {
		d.LeftToday = max(0, st.DailyTotal-len(reviewed))
	}
	// 每天的复习数按实际复习算：每个词每天只计第一次评价
	rows, err := s.db.Query(`SELECT day, COUNT(*) FROM review_log r
		WHERE r.day>=? AND r.id IN (`+firstPress+`)
		GROUP BY day`, AddDays(today, -90))
	if err != nil {
		return nil, err
	}
	m := map[string]int{}
	for rows.Next() {
		var k string
		var n int
		if err := rows.Scan(&k, &n); err != nil {
			rows.Close()
			return nil, err
		}
		m[k] = n
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := 83; i >= 0; i-- { // 最近 12 周
		day := AddDays(today, -i)
		d.Daily = append(d.Daily, DayCount{day, m[day]})
	}
	d.Streak = streak(m, today)
	d.ReviewedToday = m[today] > 0

	rows, err = s.db.Query(`SELECT due, COUNT(*) FROM items WHERE status='learning' AND due<>'' AND due>=? AND due<? GROUP BY due`, today, AddDays(today, 30))
	if err != nil {
		return nil, err
	}
	fm := map[string]int{}
	for rows.Next() {
		var k string
		var n int
		if err := rows.Scan(&k, &n); err != nil {
			rows.Close()
			return nil, err
		}
		fm[k] = n
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := 0; i < 30; i++ {
		day := AddDays(today, i)
		d.Forecast = append(d.Forecast, DayCount{day, fm[day]})
	}

	sess, err := s.Session(st, today)
	if err != nil {
		return nil, err
	}
	d.Queue = len(sess.Items)
	d.DoneToday = sess.Done
	return d, nil
}

// Stats 统计页数据。
type Stats struct {
	Dashboard         *Dashboard     `json:"dashboard"`
	ByType            map[string]int `json:"by_type"`
	ByStatus          map[string]int `json:"by_status"`
	ByLanguage        map[string]int `json:"by_language"`
	Mature            int            `json:"mature"` // 间隔 ≥ 21 天
	Young             int            `json:"young"`
	AvgEase           float64        `json:"avg_ease"`
	TotalReviews      int            `json:"total_reviews"`
	Grades30          map[string]int `json:"grades_30"`
	DailyGrades       []DayGrades    `json:"daily_grades"`
	EaseHistogram     []int          `json:"ease_histogram"`     // <1.6, <2.0, <2.4, <2.8, ≥2.8
	IntervalHistogram []int          `json:"interval_histogram"` // 1-7, 8-30, 31-90, 91-365, >365
	TopLapses         []Item         `json:"top_lapses"`
}

func groupBy(db *sql.DB, q string, args ...any) (map[string]int, error) {
	rows, err := db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := map[string]int{}
	for rows.Next() {
		var k string
		var n int
		if err := rows.Scan(&k, &n); err != nil {
			return nil, err
		}
		m[k] = n
	}
	return m, rows.Err()
}

// Stats 汇总统计页数据。复习次数 / 评价分布都按实际复习算：每个词每天只计第一次评价。
func (s *Store) Stats(st Settings, today string) (*Stats, error) {
	d, err := s.Dashboard(st, today)
	if err != nil {
		return nil, err
	}
	out := &Stats{Dashboard: d, Grades30: map[string]int{}, EaseHistogram: make([]int, 5), IntervalHistogram: make([]int, 5)}
	if out.ByType, err = groupBy(s.db, `SELECT type, COUNT(*) FROM items GROUP BY type`); err != nil {
		return nil, err
	}
	if out.ByStatus, err = groupBy(s.db, `SELECT status, COUNT(*) FROM items GROUP BY status`); err != nil {
		return nil, err
	}
	if out.ByLanguage, err = groupBy(s.db, `SELECT language, COUNT(*) FROM items GROUP BY language`); err != nil {
		return nil, err
	}
	since30 := AddDays(today, -29)
	if out.Grades30, err = groupBy(s.db, `SELECT grade, COUNT(*) FROM review_log r
		WHERE r.day>=? AND r.id IN (`+firstPress+`) GROUP BY grade`, since30); err != nil {
		return nil, err
	}
	if err := s.count(&out.Mature, `SELECT COUNT(*) FROM items WHERE status='learning' AND interval>=21`); err != nil {
		return nil, err
	}
	if err := s.count(&out.Young, `SELECT COUNT(*) FROM items WHERE status='learning' AND interval<21`); err != nil {
		return nil, err
	}
	var ae sql.NullFloat64
	if err := s.db.QueryRow(`SELECT AVG(ease) FROM items WHERE status<>'new'`).Scan(&ae); err != nil {
		return nil, err
	}
	out.AvgEase = ae.Float64
	if err := s.count(&out.TotalReviews, `SELECT COUNT(*) FROM review_log r
		WHERE r.id IN (`+firstPress+`)`); err != nil {
		return nil, err
	}
	since28 := AddDays(today, -27)
	rows, err := s.db.Query(`SELECT day, grade, COUNT(*) FROM review_log r
		WHERE r.day>=? AND r.id IN (`+firstPress+`)
		GROUP BY day, grade`, since28)
	if err != nil {
		return nil, err
	}
	type key struct {
		d, g string
	}
	gm := map[key]int{}
	for rows.Next() {
		var d, g string
		var n int
		if err := rows.Scan(&d, &g, &n); err != nil {
			rows.Close()
			return nil, err
		}
		gm[key{d, g}] = n
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := 27; i >= 0; i-- {
		day := AddDays(today, -i)
		out.DailyGrades = append(out.DailyGrades, DayGrades{day, gm[key{day, "know"}], gm[key{day, "fuzzy"}], gm[key{day, "unknown"}]})
	}
	rows, err = s.db.Query(`SELECT ease, interval FROM items WHERE status<>'new'`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var e float64
		var iv int
		if err := rows.Scan(&e, &iv); err != nil {
			rows.Close()
			return nil, err
		}
		switch {
		case e < 1.6:
			out.EaseHistogram[0]++
		case e < 2.0:
			out.EaseHistogram[1]++
		case e < 2.4:
			out.EaseHistogram[2]++
		case e < 2.8:
			out.EaseHistogram[3]++
		default:
			out.EaseHistogram[4]++
		}
		switch {
		case iv <= 7:
			out.IntervalHistogram[0]++
		case iv <= 30:
			out.IntervalHistogram[1]++
		case iv <= 90:
			out.IntervalHistogram[2]++
		case iv <= 365:
			out.IntervalHistogram[3]++
		default:
			out.IntervalHistogram[4]++
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if out.TopLapses, err = s.queryItems(`WHERE i.lapses>0 ORDER BY i.lapses DESC, i.id ASC LIMIT 8`); err != nil {
		return nil, err
	}
	return out, nil
}

// Export 完整导出结构。
type Export struct {
	Version    int         `json:"version"`
	ExportedAt string      `json:"exported_at"`
	Sentences  []Sentence  `json:"sentences"`
	Items      []Item      `json:"items"`
	Examples   []Example   `json:"examples"`
	Logs       []ReviewLog `json:"review_logs"`
}

// Export 导出全部数据。
func (s *Store) Export() (*Export, error) {
	ex := &Export{Version: 1, ExportedAt: s.now().Format(time.RFC3339)}
	var err error
	if ex.Sentences, err = s.Sentences(1<<30, 0); err != nil {
		return nil, err
	}
	if ex.Items, err = s.queryItems(`ORDER BY i.id`); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(`SELECT e.id, e.item_id, e.sentence_id, s.text, s.translation, s.source, e.match FROM examples e JOIN sentences s ON s.id=e.sentence_id ORDER BY e.id`)
	if err != nil {
		return nil, err
	}
	ex.Examples = []Example{}
	for rows.Next() {
		var e Example
		if err := rows.Scan(&e.ID, &e.ItemID, &e.SentenceID, &e.Text, &e.Translation, &e.Source, &e.Match); err != nil {
			rows.Close()
			return nil, err
		}
		ex.Examples = append(ex.Examples, e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if ex.Logs, err = s.allLogs(); err != nil {
		return nil, err
	}
	return ex, nil
}

func (s *Store) allLogs() ([]ReviewLog, error) {
	rows, err := s.db.Query(`SELECT ` + logCols + ` FROM review_log ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ReviewLog{}
	for rows.Next() {
		l, err := scanLog(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *l)
	}
	return out, rows.Err()
}

// WriteCSV 以 CSV 格式导出词条。
func (s *Store) WriteCSV(w io.Writer) error {
	items, err := s.queryItems(`ORDER BY i.id`)
	if err != nil {
		return err
	}
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"id", "type", "expression", "meaning", "ipa", "note", "tags", "status", "ease", "interval", "repetitions", "lapses", "due", "example", "translation", "created_at"})
	for _, it := range items {
		ex, tr := "", ""
		if it.Sentence != nil {
			ex, tr = it.Sentence.Text, it.Sentence.Translation
		}
		_ = cw.Write([]string{
			strconv.FormatInt(it.ID, 10), it.Type, it.Expression, it.Meaning, it.IPA, it.Note, it.Tags,
			string(it.Status), strconv.FormatFloat(it.Ease, 'f', 2, 64), strconv.Itoa(it.Interval), strconv.Itoa(it.Repetitions), strconv.Itoa(it.Lapses), it.Due,
			ex, tr, it.CreatedAt,
		})
	}
	cw.Flush()
	return cw.Error()
}

// Import 导入一份导出文件：按语言 + 表达式去重，新词条连同进度一起恢复，已有词条只补充例句。
func (s *Store) Import(ex *Export, cfg sched.Config) (added, merged int, err error) {
	if ex == nil {
		return 0, 0, fmt.Errorf("%w: 空数据", ErrInvalid)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback()
	now := s.now().Format(time.RFC3339)
	sentMap := map[int64]int64{}
	for _, sn := range ex.Sentences {
		id, err := insertSentenceTx(tx, SentenceInput{Text: sn.Text, Translation: sn.Translation, Source: sn.Source}, now)
		if err != nil {
			return 0, 0, err
		}
		sentMap[sn.ID] = id
	}
	itemMap := map[int64]int64{}
	fresh := map[int64]bool{}
	for _, it := range ex.Items {
		lang := it.Language
		if lang == "" {
			lang = "en"
		}
		norm := Normalize(it.Expression)
		if norm == "" {
			continue
		}
		existing, err := queryItems(tx, `WHERE i.language=? AND i.normalized=?`, lang, norm)
		if err != nil {
			return 0, 0, err
		}
		if len(existing) > 0 {
			itemMap[it.ID] = existing[0].ID
			merged++
			continue
		}
		st := it.State()
		if st.Status == "" {
			st = cfg.NewState()
		}
		sid := int64(0)
		if it.Sentence != nil {
			sid = sentMap[it.Sentence.ID]
		}
		created, updated := it.CreatedAt, it.UpdatedAt
		if created == "" {
			created = now
		}
		if updated == "" {
			updated = now
		}
		r, err := tx.Exec(`INSERT INTO items(language, type, expression, normalized, meaning, ipa, note, tags,
			status, ease, interval, repetitions, lapses, due, last_reviewed, review_count, sentence_id, created_at, updated_at, again_today, remain_today)
			VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			lang, NormalizeType(it.Type), strings.TrimSpace(it.Expression), norm, it.Meaning, it.IPA, it.Note, it.Tags,
			string(st.Status), st.Ease, st.Interval, st.Repetitions, st.Lapses, it.Due, it.LastReviewed, it.ReviewCount, nullableID(sid), created, updated,
			boolInt(it.AgainToday), it.RemainToday)
		if err != nil {
			return 0, 0, err
		}
		id, _ := r.LastInsertId()
		itemMap[it.ID] = id
		fresh[it.ID] = true
		added++
	}
	for _, e := range ex.Examples {
		iid, ok1 := itemMap[e.ItemID]
		sid, ok2 := sentMap[e.SentenceID]
		if !ok1 || !ok2 {
			continue
		}
		if err := linkExample(tx, iid, sid, e.Match, now); err != nil {
			return 0, 0, err
		}
	}
	for _, l := range ex.Logs {
		iid, ok := itemMap[l.ItemID]
		if !ok || !fresh[l.ItemID] {
			continue
		}
		if l.Day == "" {
			l.Day = logDay(l.ReviewedAt)
		}
		l.ItemID = iid
		if _, err := insertLog(tx, &l); err != nil {
			return 0, 0, err
		}
	}
	return added, merged, tx.Commit()
}
