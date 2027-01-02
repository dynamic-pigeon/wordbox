package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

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
        {"type": "word", "expression": "exhaust", "meaning": "v. 耗尽"}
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

func TestDailyLimits(t *testing.T) {
	s := openTest(t)
	for i := 0; i < 5; i++ {
		_, err := s.AddPayload(Payload{Sentences: []SentencePack{{Items: []ItemInput{{Expression: "word" + string(rune('a'+i)), Meaning: "x"}}}}}, sched.DefaultConfig())
		if err != nil {
			t.Fatal(err)
		}
	}
	st := DefaultSettings()
	st.DailyNew = 2
	sess, _ := s.Session(st, s.Today())
	if sess.New != 2 {
		t.Fatalf("daily_new limit ignored: %d", sess.New)
	}
	// 模糊 → 当天再来一次；认识 → 完成
	for _, it := range sess.Items {
		_, _, err := s.Review(it.ID, sched.GradeFuzzy, st.Sched, s.Now())
		if err != nil {
			t.Fatal(err)
		}
	}
	sess, _ = s.Session(st, s.Today())
	if len(sess.Items) != 2 || sess.New != 0 {
		t.Fatalf("fuzzy items should stay in queue: %+v", sess)
	}
	for _, it := range sess.Items {
		it2, _, err := s.Review(it.ID, sched.GradeKnow, st.Sched, s.Now())
		if err != nil || it2.AgainToday {
			t.Fatalf("got %+v, %v", it2, err)
		}
	}
	sess, _ = s.Session(st, s.Today())
	if len(sess.Items) != 0 {
		t.Fatalf("queue should be empty, got %d", len(sess.Items))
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
	// Normalize 边界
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

func TestDeleteExampleAndExtractedFrom(t *testing.T) {
	s := openTest(t)
	defer s.Close()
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

	// 词条必须取自原句的校验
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

// 当天答错会把 interval 清零，队列里要保留进入今天时的长期间隔供前端算记忆持久度；算法参数也要一并返回。
func TestSessionOriginIntervalAndSched(t *testing.T) {
	s := openTest(t)
	defer s.Close()
	cfg := sched.DefaultConfig()
	if _, err := s.AddPayload(Payload{Sentences: []SentencePack{{Items: []ItemInput{{Expression: "mature"}}}}}, cfg); err != nil {
		t.Fatal(err)
	}
	// 伪装成一个成熟词：间隔 60 天
	if _, err := s.db.Exec(`UPDATE items SET status='learning', interval=60 WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Review(1, sched.GradeUnknown, cfg, s.Now()); err != nil {
		t.Fatal(err)
	}
	sess, err := s.Session(DefaultSettings(), s.Today())
	if err != nil {
		t.Fatal(err)
	}
	if len(sess.Items) != 1 || sess.Items[0].Interval != 0 || sess.Items[0].OriginInterval != 60 {
		t.Fatalf("origin interval should survive the lapse: %+v", sess.Items)
	}
	if sess.Sched.RelearnSteps != 2 || sess.Sched.FuzzyFactor != 0.5 {
		t.Fatalf("sched should be returned normalized: %+v", sess.Sched)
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
