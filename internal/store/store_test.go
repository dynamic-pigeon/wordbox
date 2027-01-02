package store

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"wordbox/internal/sched"
)

func openTest(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

var payload = `{
  "sentences": [
    {
      "text": "It was not until the company exhausted every other option that it turned to the government for a bailout.",
      "translation": "直到……",
      "items": [
        {"type": "pattern", "expression": "It is not until ... that ...", "meaning": "句型：直到……才……"},
        {"type": "phrase", "expression": "turn to sb/sth for sth", "meaning": "向……寻求……"},
        {"type": "word", "expression": "bailout", "meaning": "n. 紧急纾困", "ipa": "/ˈbeɪlaʊt/"},
        {"type": "单词", "expression": "exhaust", "meaning": "v. 耗尽"}
      ]
    }
  ]
}`

func TestAddPayloadAndMerge(t *testing.T) {
	s := openTest(t)
	var p Payload
	if err := json.Unmarshal([]byte(payload), &p); err != nil {
		t.Fatal(err)
	}
	res, err := s.AddPayload(p, sched.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Added) != 4 || len(res.Merged) != 0 || res.SentenceID == 0 {
		t.Fatalf("got %+v", res)
	}
	if res.Entries[3].Type != "word" {
		t.Fatalf("chinese type alias should normalize to word: %+v", res.Entries[3])
	}
	it, err := s.GetItemByExpression("en", "Bail-Out")
	if err == nil {
		t.Fatalf("bail-out should not match bailout: %+v", it)
	}
	it, err = s.GetItemByExpression("en", "bailout")
	if err != nil {
		t.Fatal(err)
	}
	if it.Status != sched.StatusNew || it.Sentence == nil || it.Sentence.Text == "" || it.IPA == "" {
		t.Fatalf("got %+v", it)
	}
	if len(it.Examples) != 1 {
		t.Fatalf("expected 1 example, got %d", len(it.Examples))
	}

	// 第二次提交：同一个词 + 另一句话 → 合并并追加例句
	p2 := Payload{Sentences: []SentencePack{{
		Text:        "The government approved a $50bn bailout.",
		Translation: "政府批准了 500 亿美元的纾困。",
		Items:       []ItemInput{{Type: "word", Expression: "bailout", Note: "常与 approve/approve a bailout 搭配"}},
	}}}
	res2, err := s.AddPayload(p2, sched.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	if len(res2.Added) != 0 || len(res2.Merged) != 1 {
		t.Fatalf("got %+v", res2)
	}
	it, _ = s.GetItem(it.ID)
	if len(it.Examples) != 2 || it.Note == "" {
		t.Fatalf("merge should append example and note: %+v", it)
	}
}

func TestReviewFlowAndUndo(t *testing.T) {
	s := openTest(t)
	var p Payload
	_ = json.Unmarshal([]byte(payload), &p)
	res, _ := s.AddPayload(p, sched.DefaultConfig())
	cfg := sched.DefaultConfig()
	today := s.Today()

	sess, err := s.Session(DefaultSettings(), today)
	if err != nil {
		t.Fatal(err)
	}
	if len(sess.Items) != 4 || sess.New != 4 || sess.Reviews != 0 {
		t.Fatalf("session = %+v", sess)
	}
	if sess.Items[0].Kind != "new" || sess.Items[0].Preview.Know == "" {
		t.Fatalf("bad session item %+v", sess.Items[0])
	}

	// 认识 → 明天到期
	id := res.Entries[2].ID
	it, logID, err := s.Review(id, sched.GradeKnow, cfg, s.Now())
	if err != nil {
		t.Fatal(err)
	}
	if it.Interval != 1 || it.Status != sched.StatusLearning || it.Due != AddDays(today, 1) {
		t.Fatalf("got %+v", it)
	}
	sess, _ = s.Session(DefaultSettings(), today)
	if len(sess.Items) != 3 {
		t.Fatalf("reviewed item should leave the new queue, got %d", len(sess.Items))
	}
	logs, _ := s.Logs(id, 10)
	if len(logs) != 1 || logs[0].Grade != sched.GradeKnow || logs[0].Before.Status != sched.StatusNew {
		t.Fatalf("logs = %+v", logs)
	}

	// 撤销 → 回到 new
	it, err = s.Undo(logID)
	if err != nil {
		t.Fatal(err)
	}
	if it.Status != sched.StatusNew || it.Interval != 0 || it.Due != "" || it.ReviewCount != 0 {
		t.Fatalf("undo failed: %+v", it)
	}
	if _, err := s.Undo(logID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("undo twice should be not found, got %v", err)
	}

	// 不认识 → 长期间隔清零、明天到期，但今天还要再答对 2 次
	tomorrow := AddDays(today, 1)
	_, _, _ = s.Review(id, sched.GradeUnknown, cfg, s.Now())
	it, _ = s.GetItem(id)
	if it.Due != tomorrow || it.Lapses != 1 || !it.AgainToday || it.RemainToday != 2 {
		t.Fatalf("got %+v", it)
	}
	sess, _ = s.Session(DefaultSettings(), today)
	if len(sess.Items) != 4 || sess.Items[0].ID != id || sess.Items[0].Kind != "review" || sess.Items[0].First || sess.Items[0].Preview.Know != "今天再练" {
		t.Fatalf("lapsed item should lead today's queue: %+v", sess.Items)
	}
	it, _, _ = s.Review(id, sched.GradeKnow, cfg, s.Now())
	if !it.AgainToday || it.RemainToday != 1 || it.Interval != 0 || it.Due != tomorrow {
		t.Fatalf("re-appearance must not touch long-term schedule: %+v", it)
	}
	sess, _ = s.Session(DefaultSettings(), today)
	if sess.Items[0].Preview.Know != "明天" || sess.Done != 0 {
		t.Fatalf("preview/done = %+v / %d", sess.Items[0].Preview, sess.Done)
	}
	it, _, _ = s.Review(id, sched.GradeKnow, cfg, s.Now())
	if it.AgainToday || it.RemainToday != 0 || it.Interval != 0 {
		t.Fatalf("got %+v", it)
	}

	// 重新打开：进度与计数来自数据库，最近一次评价可撤销；三档计数只算每个词今天第一次的评价
	sess, _ = s.Session(DefaultSettings(), today)
	if sess.Done != 1 || sess.Grades["unknown"] != 1 || sess.Grades["know"] != 0 || sess.Grades["fuzzy"] != 0 {
		t.Fatalf("session progress not persisted: done=%d grades=%+v", sess.Done, sess.Grades)
	}
	if sess.LastLog == nil || sess.LastLog.Grade != sched.GradeKnow || sess.LastLog.ItemID != id {
		t.Fatalf("last log = %+v", sess.LastLog)
	}

	// Dashboard
	d, err := s.Dashboard(DefaultSettings(), today)
	if err != nil {
		t.Fatal(err)
	}
	if d.Total != 4 || d.DoneToday != 1 || d.ReviewedToday != true || d.Streak != 1 || d.Queue != 3 {
		t.Fatalf("dashboard = %+v", d)
	}
	if len(d.Forecast) != 30 || len(d.Daily) != 84 {
		t.Fatalf("forecast/daily length wrong")
	}
	// 新词上限：今日已学 1 个新词 → 只剩 3 个新词
	if d.NewToday != DefaultSettings().DailyNew-1 {
		t.Fatalf("new today = %d", d.NewToday)
	}
}

func TestExportImportRoundTrip(t *testing.T) {
	a := openTest(t)
	var p Payload
	_ = json.Unmarshal([]byte(payload), &p)
	res, _ := a.AddPayload(p, sched.DefaultConfig())
	_, _, _ = a.Review(res.Entries[0].ID, sched.GradeKnow, sched.DefaultConfig(), a.Now())
	_, _ = a.SetStatus(res.Entries[1].ID, sched.StatusMastered)

	ex, err := a.Export()
	if err != nil {
		t.Fatal(err)
	}
	if len(ex.Items) != 4 || len(ex.Sentences) != 1 || len(ex.Examples) != 4 || len(ex.Logs) != 1 {
		t.Fatalf("export = %+v", ex)
	}

	b := openTest(t)
	added, merged, err := b.Import(ex, sched.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	if added != 4 || merged != 0 {
		t.Fatalf("added=%d merged=%d", added, merged)
	}
	it, _ := b.GetItemByExpression("en", "bailout")
	if it == nil || it.Status != sched.StatusNew || len(it.Examples) != 1 {
		t.Fatalf("imported item = %+v", it)
	}
	learned, _ := b.GetItemByExpression("en", "it is not until ... that ...")
	if learned.Interval != 1 || learned.ReviewCount != 1 {
		t.Fatalf("progress should be restored: %+v", learned)
	}
	// 再导一次 → 全部合并
	added, merged, _ = b.Import(ex, sched.DefaultConfig())
	if added != 0 || merged != 4 {
		t.Fatalf("re-import: added=%d merged=%d", added, merged)
	}

	var buf bytes.Buffer
	if err := b.WriteCSV(&buf); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(buf.Bytes(), []byte("bailout")) {
		t.Fatalf("csv missing item")
	}
}

func TestUpdateDeleteAndValidation(t *testing.T) {
	s := openTest(t)
	res, err := s.AddPayload(Payload{Sentences: []SentencePack{{Items: []ItemInput{{Expression: "alpha"}, {Expression: "beta"}}}}}, sched.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	alpha := res.Entries[0].ID
	if _, err := s.UpdateItem(alpha, ItemInput{Expression: "beta"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("duplicate should be invalid: %v", err)
	}
	it, err := s.UpdateItem(alpha, ItemInput{Expression: "Alpha", Meaning: "n. 阿尔法", Type: "word"})
	if err != nil || it.Meaning != "n. 阿尔法" || it.Expression != "Alpha" {
		t.Fatalf("update: %+v %v", it, err)
	}
	if _, err := s.ResetItem(alpha, sched.DefaultConfig()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.MakeDue(alpha); err != nil {
		t.Fatal(err)
	}
	it, _ = s.GetItem(alpha)
	if it.Status != sched.StatusLearning || it.Due != s.Today() {
		t.Fatalf("make due: %+v", it)
	}
	// 列表按"今天到期"筛（学习日以服务端为准）：只有安排到今天的 alpha
	due, dueTotal, _ := s.ListItems(ItemFilter{Status: "due"})
	if dueTotal != 1 || len(due) != 1 || due[0].ID != alpha {
		t.Fatalf("due list = %d/%d %+v", len(due), dueTotal, due)
	}
	if _, _, err := s.Review(9999, sched.GradeKnow, sched.DefaultConfig(), s.Now()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want not found, got %v", err)
	}
	if _, _, err := s.Review(alpha, "great", sched.DefaultConfig(), s.Now()); !errors.Is(err, ErrInvalid) {
		t.Fatalf("want invalid, got %v", err)
	}
	if err := s.DeleteItem(alpha); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteItem(alpha); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want not found, got %v", err)
	}
	items, total, _ := s.ListItems(ItemFilter{Q: "beta"})
	if total != 1 || len(items) != 1 {
		t.Fatalf("list = %d/%d", len(items), total)
	}
}

func TestNormalize(t *testing.T) {
	for in, want := range map[string]string{"  Take  It into Account. ": "take it into account", "“resilient”": "resilient", "well-known": "well-known"} {
		if got := Normalize(in); got != want {
			t.Errorf("normalize(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDailyTotalCap(t *testing.T) {
	s := openTest(t)
	var ids []int64
	for i := 0; i < 6; i++ {
		res, err := s.AddPayload(Payload{Sentences: []SentencePack{{Items: []ItemInput{{Expression: "cap" + string(rune('a'+i))}}}}}, sched.DefaultConfig())
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, res.Entries[0].ID)
	}
	st := DefaultSettings()
	st.DailyTotal = 3
	today := s.Today()

	// 6 个新词，总量 3 → 只出 3 个
	sess, _ := s.Session(st, today)
	if len(sess.Items) != 3 || sess.New != 3 {
		t.Fatalf("want 3 new, got %+v", sess)
	}
	d, _ := s.Dashboard(st, today)
	if d.LeftToday != 3 || d.DailyTotal != 3 {
		t.Fatalf("quota before: %+v", d)
	}

	// 学完这 3 个（其中 1 个答错 → 重新排队，今天仍到期）
	cfg := sched.DefaultConfig()
	for i, it := range sess.Items {
		g := sched.GradeKnow
		if i == 0 {
			g = sched.GradeUnknown
		}
		if _, _, err := s.Review(it.ID, g, cfg, s.Now()); err != nil {
			t.Fatal(err)
		}
	}
	// 再生成队列：只剩那个答错的词（它不重复占额度），新词不再出现
	sess, _ = s.Session(st, today)
	if len(sess.Items) != 1 || sess.Items[0].ID != ids[0] || sess.Items[0].Kind != "review" {
		t.Fatalf("only the lapsed item should remain: %+v", sess.Items)
	}
	d, _ = s.Dashboard(st, today)
	if d.LeftToday != 0 || d.DistinctToday != 3 {
		t.Fatalf("quota after: left=%d distinct=%d", d.LeftToday, d.DistinctToday)
	}

	// 答错的词要答对 2 次才完成；新词不再出现（daily_new 还允许也不出）
	for i := 0; i < 2; i++ {
		if _, _, err := s.Review(ids[0], sched.GradeKnow, cfg, s.Now()); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			sess, _ = s.Session(st, today)
			if len(sess.Items) != 1 {
				t.Fatalf("lapsed item needs 2 hits, got %+v", sess.Items)
			}
		}
	}
	sess, _ = s.Session(st, today)
	if len(sess.Items) != 0 {
		t.Fatalf("queue should be empty under the cap, got %d", len(sess.Items))
	}

	// 到期复习优先于新词：明天，总量 4，有 3 个到期 → 3 复习 + 1 新词
	tomorrow := AddDays(today, 1)
	st.DailyTotal = 4
	sess, _ = s.Session(st, tomorrow)
	reviews, fresh := 0, 0
	for _, it := range sess.Items {
		if it.Kind == "review" {
			reviews++
		} else {
			fresh++
		}
	}
	if reviews != 3 || fresh != 1 {
		t.Fatalf("want 3 reviews + 1 new, got %d/%d: %+v", reviews, fresh, sess.Items)
	}

	// 每日新词仍单独生效：总量 10、每日新词 1 → 明天 3 复习 + 1 新词
	st.DailyTotal, st.DailyNew = 10, 1
	sess, _ = s.Session(st, tomorrow)
	fresh = 0
	for _, it := range sess.Items {
		if it.Kind == "new" {
			fresh++
		}
	}
	if fresh != 1 {
		t.Fatalf("daily_new should still cap new items, got %d", fresh)
	}

	// 保存时校验
	st.DailyTotal = -5
	if saved, err := s.SaveSettings(st); err != nil || saved.DailyTotal != 0 {
		t.Fatalf("negative total should be clamped: %d %v", saved.DailyTotal, err)
	}
}

// 每日复习上限：到期复习超出上限时顺延到以后。
func TestDailyReviewCap(t *testing.T) {
	s := openTest(t)
	cfg := sched.DefaultConfig()
	for _, w := range []string{"a", "b", "c"} {
		if _, err := s.AddPayload(Payload{Sentences: []SentencePack{{Items: []ItemInput{{Expression: w}}}}}, cfg); err != nil {
			t.Fatal(err)
		}
	}
	// 三个词今天认识 → 明天到期
	for id := int64(1); id <= 3; id++ {
		if _, _, err := s.Review(id, sched.GradeKnow, cfg, s.Now()); err != nil {
			t.Fatal(err)
		}
	}
	tomorrow := AddDays(s.Today(), 1)
	st := DefaultSettings()
	if sess, _ := s.Session(st, tomorrow); sess.Reviews != 3 {
		t.Fatalf("setup: want 3 reviews due tomorrow, got %+v", sess)
	}
	st.DailyReview = 2
	sess, _ := s.Session(st, tomorrow)
	if sess.Reviews != 2 || len(sess.Items) != 2 {
		t.Fatalf("daily_review cap ignored: %+v", sess)
	}
}

// 进入当天时的长期间隔要从当天的第一条复习记录里取：答错会把 interval 清零，原值不能丢。
func TestOriginInterval(t *testing.T) {
	s := openTest(t)
	cfg := sched.DefaultConfig()
	if _, err := s.AddPayload(Payload{Sentences: []SentencePack{{Items: []ItemInput{{Expression: "mature"}}}}}, cfg); err != nil {
		t.Fatal(err)
	}
	// 伪装成一个成熟词：间隔 60 天
	if _, err := s.db.Exec(`UPDATE items SET status='learning', interval=60 WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	today := s.Today()
	if iv, err := s.OriginInterval(1, today); err != nil || iv != 60 {
		t.Fatalf("before any press: %d %v", iv, err)
	}
	if _, _, err := s.Review(1, sched.GradeUnknown, cfg, s.Now()); err != nil {
		t.Fatal(err)
	}
	if it, _ := s.GetItem(1); it.Interval != 0 {
		t.Fatalf("lapse should zero the interval: %+v", it)
	}
	if iv, err := s.OriginInterval(1, today); err != nil || iv != 60 {
		t.Fatalf("origin interval should survive the lapse: %d %v", iv, err)
	}
	if _, err := s.OriginInterval(999, today); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing item: %v", err)
	}
}

func TestDeleteExample(t *testing.T) {
	s := openTest(t)
	cfg := sched.DefaultConfig()
	if _, err := s.AddPayload(Payload{Sentences: []SentencePack{
		{Text: "He ended up paying the bill.", Items: []ItemInput{{Expression: "end up", Meaning: "最终（做某事）"}}},
	}}, cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddPayload(Payload{Sentences: []SentencePack{
		{Text: "We ended up staying home.", Items: []ItemInput{{Expression: "end up"}}},
		{Text: "It ended up being fine.", Items: []ItemInput{{Expression: "end up"}}},
	}}, cfg); err != nil {
		t.Fatal(err)
	}
	it, err := s.GetItemByExpression("en", "end up")
	if err != nil {
		t.Fatal(err)
	}
	if len(it.Examples) != 3 {
		t.Fatalf("examples = %d", len(it.Examples))
	}
	first := it.Examples[0]
	// 删除主例句：顺延到下一条，原句无人引用则一并删除
	if _, err := s.DeleteExampleByID(first.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeleteExampleByID(first.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleting twice should be not found, got %v", err)
	}
	it, _ = s.GetItemByExpression("en", "end up")
	if len(it.Examples) != 2 || it.Sentence == nil || it.Sentence.ID == first.SentenceID {
		t.Fatalf("after delete: examples=%d sentence=%+v", len(it.Examples), it.Sentence)
	}
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM sentences WHERE id=?`, first.SentenceID).Scan(&n)
	if n != 0 {
		t.Fatalf("orphan sentence not removed")
	}
	for _, ex := range append([]Example(nil), it.Examples...) {
		if _, err := s.DeleteExampleByID(ex.ID); err != nil {
			t.Fatal(err)
		}
	}
	it, _ = s.GetItemByExpression("en", "end up")
	if len(it.Examples) != 0 || it.Sentence != nil {
		t.Fatalf("after delete all: examples=%d sentence=%+v", len(it.Examples), it.Sentence)
	}

	// match（句中实际形式）落到 examples，并作为主例句的 sentence_match 返回
	if _, err := s.AddPayload(Payload{Sentences: []SentencePack{
		{Text: "The government took inflation into account.", Items: []ItemInput{{Expression: "take ... into account", Match: "took ... into account"}}},
	}}, cfg); err != nil {
		t.Fatal(err)
	}
	it, err = s.GetItemByExpression("en", "take ... into account")
	if err != nil {
		t.Fatal(err)
	}
	if it.SentenceMatch != "took ... into account" || len(it.Examples) != 1 || it.Examples[0].Match != "took ... into account" {
		t.Fatalf("match not persisted: sentence_match=%q examples=%+v", it.SentenceMatch, it.Examples)
	}
	ex, err := s.Export()
	if err != nil || len(ex.Examples) == 0 || ex.Examples[len(ex.Examples)-1].Match != "took ... into account" {
		t.Fatalf("export lost match: %v %+v", err, ex)
	}
}

// 词条必须取自原句的校验
func TestExtractedFrom(t *testing.T) {
	cases := []struct {
		sentence, expr string
		ok             bool
	}{
		{"He ended up paying the bill.", "end up", true},
		{"He ended up paying the bill.", "pay the bill", true},
		{"She's as stubborn as a mule.", "as ... as", true},
		{"I'd rather you didn't smoke.", "would rather sb did", true},
		{"The government approved a $50bn bailout.", "bailout", true},
		{"The government approved a $50bn bailout.", "bail out", true},
		{"He ended up paying the bill.", "pay off the loan", false},
		{"The government approved a bailout.", "stem cell", false},
		{"", "anything", false},
	}
	for _, c := range cases {
		if got := ExtractedFrom(c.sentence, c.expr); got != c.ok {
			t.Errorf("ExtractedFrom(%q, %q) = %v, want %v (miss=%v)", c.sentence, c.expr, got, c.ok, NotExtracted(c.sentence, c.expr))
		}
	}
}

func TestSameDayMechanics(t *testing.T) {
	s := openTest(t)
	defer s.Close()
	cfg := sched.DefaultConfig()
	st := DefaultSettings()
	today := s.Today()
	tomorrow := AddDays(today, 1)
	if _, err := s.AddPayload(Payload{Sentences: []SentencePack{{Text: "He ended up paying the bill.", Items: []ItemInput{{Expression: "end up"}}}}}, cfg); err != nil {
		t.Fatal(err)
	}
	id := int64(1)

	// 新词：模糊 → 当天再来（1 次），长期 1 天后
	it, _, _ := s.Review(id, sched.GradeFuzzy, cfg, s.Now())
	if !it.AgainToday || it.RemainToday != 1 || it.Due != tomorrow || it.Status != sched.StatusLearning {
		t.Fatalf("fuzzy: %+v", it)
	}
	// 再来时又不认识 → 重新要求 2 次，长期不变
	it, _, _ = s.Review(id, sched.GradeUnknown, cfg, s.Now())
	if !it.AgainToday || it.RemainToday != 2 || it.Due != tomorrow || it.Lapses != 0 {
		t.Fatalf("re-appearance unknown must not touch long-term: %+v", it)
	}
	// 模糊：保持 2 次
	it, _, _ = s.Review(id, sched.GradeFuzzy, cfg, s.Now())
	if it.RemainToday != 2 {
		t.Fatalf("fuzzy on re-appearance: %+v", it)
	}
	it, logID, _ := s.Review(id, sched.GradeKnow, cfg, s.Now())
	if it.RemainToday != 1 {
		t.Fatalf("got %+v", it)
	}
	// 撤销 → 回到 2 次
	it, err := s.Undo(logID)
	if err != nil || it.RemainToday != 2 || !it.AgainToday {
		t.Fatalf("undo same-day: %+v %v", it, err)
	}
	it, _, _ = s.Review(id, sched.GradeKnow, cfg, s.Now())
	it, _, _ = s.Review(id, sched.GradeKnow, cfg, s.Now())
	if it.AgainToday {
		t.Fatalf("should be done today: %+v", it)
	}
	// 进度：1 个完成；队列空
	sess, _ := s.Session(st, today)
	if sess.Done != 1 || len(sess.Items) != 0 {
		t.Fatalf("done=%d queue=%+v", sess.Done, sess.Items)
	}

	// 学习中标记已掌握：记日志、计入进度、可撤销
	if _, err := s.AddPayload(Payload{Sentences: []SentencePack{{Items: []ItemInput{{Expression: "bill"}}}}}, cfg); err != nil {
		t.Fatal(err)
	}
	sess, _ = s.Session(st, today)
	m, logID, err := s.MasterFromStudy(2, s.Now())
	if err != nil || m.Status != sched.StatusMastered || logID == 0 {
		t.Fatalf("master: %+v %v", m, err)
	}
	sess, _ = s.Session(st, today)
	if sess.Done != 2 || len(sess.Items) != 0 {
		t.Fatalf("after master: done=%d queue=%+v", sess.Done, sess.Items)
	}
	if it, err = s.Undo(logID); err != nil || it.Status != sched.StatusNew {
		t.Fatalf("undo master: %+v %v", it, err)
	}

	// 第二天：again 标记不遗留；当天到期的 2 个词都在队列里
	sess, _ = s.Session(st, tomorrow)
	if len(sess.Items) != 2 {
		t.Fatalf("tomorrow queue: %+v", sess.Items)
	}
	for _, si := range sess.Items {
		if si.AgainToday || !si.First {
			t.Fatalf("stale again flag: %+v", si)
		}
	}
}

// 学习卡片显示的例句由服务端从该词全部例句里随机挑；再练时 POST /api/review 也会再抽一句。
func TestSessionPicksRandomExample(t *testing.T) {
	s := openTest(t)
	defer s.Close()
	cfg := sched.DefaultConfig()
	p := Payload{Sentences: []SentencePack{
		{Text: "He ended up paying the bill.", Items: []ItemInput{{Expression: "end up"}}},
		{Text: "We ended up staying home.", Items: []ItemInput{{Expression: "end up"}}},
	}}
	if _, err := s.AddPayload(p, cfg); err != nil {
		t.Fatal(err)
	}
	seen := map[string]int{}
	for i := 0; i < 40; i++ {
		sess, err := s.Session(DefaultSettings(), s.Today())
		if err != nil || len(sess.Items) != 1 || sess.Items[0].Sentence == nil {
			t.Fatalf("session = %+v %v", sess, err)
		}
		seen[sess.Items[0].Sentence.Text]++
	}
	if len(seen) != 2 {
		t.Fatalf("both examples should come up over 40 draws: %v", seen)
	}
	ex, err := s.RandomExample(1)
	if err != nil || ex == nil || (ex.Text != "He ended up paying the bill." && ex.Text != "We ended up staying home.") {
		t.Fatalf("RandomExample = %+v %v", ex, err)
	}
	if ex, err := s.RandomExample(999); err != nil || ex != nil {
		t.Fatalf("item without examples should give nil: %+v %v", ex, err)
	}
	if sess, _ := s.Session(DefaultSettings(), s.Today()); sess.Items[0].Examples != nil {
		t.Fatalf("session should not ship every example, only the pick: %+v", sess.Items[0].Examples)
	}
}

// 复习记录按实际复习算：一个词一次学习只记第一次评价；当天再练的重复按键只用于撤销，不进记录、
// 不计入复习次数和统计，跨天后被删除。
func TestLogsKeepFirstPressPerDay(t *testing.T) {
	s := openTest(t)
	cfg := sched.DefaultConfig()
	st := DefaultSettings()
	if _, err := s.AddPayload(Payload{Sentences: []SentencePack{{Items: []ItemInput{{Expression: "bailout"}}}}}, cfg); err != nil {
		t.Fatal(err)
	}
	today := s.Today()
	tomorrow := AddDays(today, 1)
	raw := func() int {
		var n int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM review_log WHERE item_id=1`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	// 不认识 → 认识 → 认识：三次按键，一次学习
	for _, g := range []sched.Grade{sched.GradeUnknown, sched.GradeKnow} {
		if _, _, err := s.Review(1, g, cfg, s.Now()); err != nil {
			t.Fatal(err)
		}
	}
	_, lastID, err := s.Review(1, sched.GradeKnow, cfg, s.Now())
	if err != nil {
		t.Fatal(err)
	}
	if raw() != 3 {
		t.Fatalf("same-day presses should each be logged for undo: %d", raw())
	}
	logs, err := s.Logs(1, 10)
	if err != nil || len(logs) != 1 || logs[0].Grade != sched.GradeUnknown {
		t.Fatalf("review record should be the first press only: %+v %v", logs, err)
	}
	it, _ := s.GetItem(1)
	if it.ReviewCount != 1 {
		t.Fatalf("review_count should count actual reviews, got %d", it.ReviewCount)
	}
	// 撤销最后一次再练：记录与次数不变
	if _, err := s.Undo(lastID); err != nil {
		t.Fatal(err)
	}
	if it, _ = s.GetItem(1); it.ReviewCount != 1 || raw() != 2 {
		t.Fatalf("undo of a re-press must not touch review_count: %+v raw=%d", it, raw())
	}
	// 统计按实际复习算
	d, err := s.Dashboard(st, today)
	if err != nil {
		t.Fatal(err)
	}
	if last := d.Daily[len(d.Daily)-1]; last.Date != today || last.Count != 1 {
		t.Fatalf("today's heatmap should count 1 review: %+v", last)
	}
	stats, err := s.Stats(st, today)
	if err != nil {
		t.Fatal(err)
	}
	last := stats.DailyGrades[len(stats.DailyGrades)-1]
	if stats.TotalReviews != 1 || last.Know != 0 || last.Unknown != 1 || stats.Grades30["unknown"] != 1 || stats.Grades30["know"] != 0 {
		t.Fatalf("stats should follow actual reviews: total=%d today=%+v grades30=%+v", stats.TotalReviews, last, stats.Grades30)
	}
	// 跨天：第一次评价的记录保留，再练的记录删除
	first := logs[0].ID
	if _, err := s.Session(st, tomorrow); err != nil {
		t.Fatal(err)
	}
	if raw() != 1 {
		t.Fatalf("re-press records should be deleted after the day: %d", raw())
	}
	if logs, _ = s.Logs(1, 10); len(logs) != 1 || logs[0].ID != first {
		t.Fatalf("first press must survive: %+v", logs)
	}
}

// 学习日从凌晨 4 点开始：0~4 点的复习算前一天，到期日按学习日算；"当天再练"标记到次日 4 点才清。
func TestDayStartsAtFour(t *testing.T) {
	s := openTest(t)
	cfg := sched.DefaultConfig()
	st := DefaultSettings()
	night := time.Date(2027, 1, 3, 2, 0, 0, 0, time.Local) // 凌晨 2 点 → 学习日 01-02
	s.now = func() time.Time { return night }
	if _, err := s.AddPayload(Payload{Sentences: []SentencePack{{Items: []ItemInput{{Expression: "alpha"}, {Expression: "beta"}}}}}, cfg); err != nil {
		t.Fatal(err)
	}
	if s.Today() != "2027-01-02" {
		t.Fatalf("02:00 should belong to the previous learning day, got %s", s.Today())
	}
	it, _, err := s.Review(1, sched.GradeKnow, cfg, s.Now())
	if err != nil {
		t.Fatal(err)
	}
	if it.Due != "2027-01-03" {
		t.Fatalf("due should be learning day + 1, got %s", it.Due)
	}
	if logs, _ := s.Logs(1, 10); len(logs) != 1 || logs[0].Day != "2027-01-02" {
		t.Fatalf("log should be filed under the learning day: %+v", logs)
	}
	if _, _, err := s.Review(2, sched.GradeUnknown, cfg, s.Now()); err != nil {
		t.Fatal(err)
	}
	// 凌晨：两个词都算 01-02 的；beta 还要今天再练
	sess, err := s.Session(st, "2027-01-02")
	if err != nil {
		t.Fatal(err)
	}
	if sess.Done != 1 || len(sess.Items) != 1 || sess.Items[0].ID != 2 || !sess.Items[0].AgainToday {
		t.Fatalf("night session = %+v", sess)
	}
	// 4 点后：新的一天，alpha 到期，beta 的再练标记清掉
	s.now = func() time.Time { return night.Add(2*time.Hour + 30*time.Minute) }
	if s.Today() != "2027-01-03" {
		t.Fatalf("04:30 should start a new learning day, got %s", s.Today())
	}
	sess, err = s.Session(st, "2027-01-03")
	if err != nil {
		t.Fatal(err)
	}
	if len(sess.Items) != 2 {
		t.Fatalf("04:30 session = %+v", sess.Items)
	}
	for _, si := range sess.Items {
		if si.Kind != "review" || !si.First || si.AgainToday {
			t.Fatalf("new day should treat both as fresh reviews: %+v", si)
		}
	}
	if sess.Done != 0 || sess.Grades["know"] != 0 || sess.Grades["unknown"] != 0 {
		t.Fatalf("counts should reset with the day: done=%d grades=%+v", sess.Done, sess.Grades)
	}
}

// 旧库（review_log 没有 day 列）打开时补列并按 reviewed_at 回填学习日，复习次数按新口径重算；
// 以前各天再练的重复记录在启动时清理。
func TestMigrateOldReviewLog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE review_log (
		id INTEGER PRIMARY KEY AUTOINCREMENT, item_id INTEGER NOT NULL, grade TEXT NOT NULL,
		ease_before REAL NOT NULL, interval_before INTEGER NOT NULL, reps_before INTEGER NOT NULL, lapses_before INTEGER NOT NULL,
		status_before TEXT NOT NULL, due_before TEXT NOT NULL, ease_after REAL NOT NULL, interval_after INTEGER NOT NULL,
		reps_after INTEGER NOT NULL, lapses_after INTEGER NOT NULL, status_after TEXT NOT NULL, due_after TEXT NOT NULL,
		reviewed_at TEXT NOT NULL, again_before INTEGER NOT NULL DEFAULT 0, remain_before INTEGER NOT NULL DEFAULT 0,
		again_after INTEGER NOT NULL DEFAULT 0, remain_after INTEGER NOT NULL DEFAULT 0)`); err != nil {
		t.Fatal(err)
	}
	// item 1 在学习日 2026-01-02 按了三次（最后一次已是 01-03 凌晨 1 点），item 2 在 2026-01-01 一次；都早于今天
	for _, r := range [][3]any{
		{1, "unknown", "2026-01-02T22:00:00+08:00"},
		{1, "know", "2026-01-02T22:05:00+08:00"},
		{1, "know", "2026-01-03T01:00:00+08:00"},
		{2, "know", "2026-01-01T09:00:00+08:00"},
	} {
		if _, err := db.Exec(`INSERT INTO review_log(item_id, grade, ease_before, interval_before, reps_before, lapses_before, status_before, due_before,
			ease_after, interval_after, reps_after, lapses_after, status_after, due_after, reviewed_at)
			VALUES (?,?,'new',0,0,0,'new','','learning',1,1,0,'learning','2026-01-03',?)`, r[0], r[1], r[2]); err != nil {
			t.Fatal(err)
		}
	}
	// 旧版的 review_count 按每次按键累加：item 1 按了 3 次
	if _, err := db.Exec(schema[1]); err != nil {
		t.Fatal(err)
	}
	for i, rc := range []int{3, 1} {
		name := string(rune('a' + i))
		if _, err := db.Exec(`INSERT INTO items(id, language, type, expression, normalized, status, review_count, created_at, updated_at)
			VALUES (?, 'en', 'word', ?, ?, 'learning', ?, '', '')`, i+1, name, name, rc); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	// 复习次数按新口径重算：每个词每天只记第一次评价
	var rc1, rc2 int
	_ = s.db.QueryRow(`SELECT review_count FROM items WHERE id=1`).Scan(&rc1)
	_ = s.db.QueryRow(`SELECT review_count FROM items WHERE id=2`).Scan(&rc2)
	if rc1 != 1 || rc2 != 1 {
		t.Fatalf("review_count should be recounted on migration: %d / %d", rc1, rc2)
	}
	rows, err := s.db.Query(`SELECT id, day FROM review_log ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got [][2]any
	for rows.Next() {
		var id int64
		var day string
		if err := rows.Scan(&id, &day); err != nil {
			t.Fatal(err)
		}
		got = append(got, [2]any{id, day})
	}
	// 凌晨 1 点那次也算 2026-01-02 的再练 → 删除；item 2 的记录保留
	if len(got) != 2 || got[0][0] != int64(1) || got[0][1] != "2026-01-02" || got[1][0] != int64(4) || got[1][1] != "2026-01-01" {
		t.Fatalf("after migration: %+v", got)
	}
}

// 撤销"太熟了"（学习中标记已掌握）不该动复习次数：标记时不 +1，撤销时也不 -1。
func TestUndoMasterKeepsReviewCount(t *testing.T) {
	s := openTest(t)
	cfg := sched.DefaultConfig()
	if _, err := s.AddPayload(Payload{Sentences: []SentencePack{{Items: []ItemInput{{Expression: "alpha"}}}}}, cfg); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Review(1, sched.GradeKnow, cfg, s.Now()); err != nil {
		t.Fatal(err)
	}
	if it, _ := s.GetItem(1); it.ReviewCount != 1 {
		t.Fatalf("setup: review_count = %d", it.ReviewCount)
	}
	s.now = func() time.Time { return time.Now().AddDate(0, 0, 1) } // 第二天第一次出现就点"太熟了"
	m, logID, err := s.MasterFromStudy(1, s.Now())
	if err != nil || m.ReviewCount != 1 {
		t.Fatalf("master should not count as a review: %+v %v", m, err)
	}
	if it, err := s.Undo(logID); err != nil || it.ReviewCount != 1 || it.Status != sched.StatusLearning {
		t.Fatalf("undo master must keep review_count: %+v %v", it, err)
	}
}
