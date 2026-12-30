package store

import (
	"errors"
	"testing"

	"wordbox/internal/sched"
)

func TestPreferencesLifecycle(t *testing.T) {
	s := openTest(t)
	p, err := s.GetPreferences()
	if err != nil {
		t.Fatal(err)
	}
	if !p.AutoRecord || p.MaxPerSentence != 6 || p.Onboarded || len(p.Focus) != 3 || p.Goal != "" {
		t.Fatalf("defaults wrong: %+v", p)
	}

	p.Goal = "雅思 7 分"
	p.MaxPerSentence = 4
	p.Topics = []string{" 商业 ", "商业", ""}
	p.Focus = []string{"PHRASE", "pattern", "phrase"}
	saved, err := s.SavePreferences(p)
	if err != nil {
		t.Fatal(err)
	}
	if saved.MaxPerSentence != 4 || len(saved.Topics) != 1 || saved.Topics[0] != "商业" || len(saved.Focus) != 2 || saved.Focus[0] != "phrase" {
		t.Fatalf("normalize failed: %+v", saved)
	}
	if saved.UpdatedAt == "" {
		t.Fatal("updated_at should be set")
	}

	again, _ := s.GetPreferences()
	if again.Goal != "雅思 7 分" {
		t.Fatalf("not persisted: %+v", again)
	}

	withNote, err := s.AddPrefNote("用户：bailout 太简单")
	if err != nil || len(withNote.Notes) != 1 {
		t.Fatalf("add note: %+v %v", withNote, err)
	}
	dup, _ := s.AddPrefNote("用户：bailout 太简单")
	if len(dup.Notes) != 1 {
		t.Fatalf("duplicate note should be ignored: %+v", dup.Notes)
	}
	empty, _ := s.AddPrefNote("   ")
	if len(empty.Notes) != 1 {
		t.Fatalf("blank note should be ignored")
	}

	// 不设上下限：大于 20 和等于 0 的值都原样保存
	p.MaxPerSentence = 99
	saved, _ = s.SavePreferences(p)
	if saved.MaxPerSentence != 99 {
		t.Fatalf("max should not be clamped, got %d", saved.MaxPerSentence)
	}
	p.MaxPerSentence = 0
	saved, _ = s.SavePreferences(p)
	if saved.MaxPerSentence != 0 {
		t.Fatalf("max=0 should be kept, got %d", saved.MaxPerSentence)
	}
}

func TestMarkMastered(t *testing.T) {
	s := openTest(t)
	res, _ := s.AddPayload(Payload{Sentences: []SentencePack{{Items: []ItemInput{{Expression: "alpha", Meaning: "n. 阿尔法"}}}}}, cfg())
	id := res.Entries[0].ID

	action, _, err := s.MarkMastered("en", "Alpha")
	if err != nil || action != "updated" {
		t.Fatalf("got %q %v", action, err)
	}
	it, _ := s.GetItem(id)
	if string(it.Status) != "mastered" {
		t.Fatalf("should be mastered: %+v", it)
	}
	action, _, _ = s.MarkMastered("en", "alpha")
	if action != "already" {
		t.Fatalf("second time should be already, got %q", action)
	}

	// 不存在 → 新建为已掌握；之后 add 同一表达只合并不改变状态
	action, newID, err := s.MarkMastered("en", "well-known")
	if err != nil || action != "added" {
		t.Fatalf("got %q %v", action, err)
	}
	known, _ := s.GetItemByExpression("en", "well-known")
	if known == nil || known.ID != newID || string(known.Status) != "mastered" {
		t.Fatalf("created item = %+v", known)
	}
	s.AddPayload(Payload{Sentences: []SentencePack{{Items: []ItemInput{{Expression: "well-known", Meaning: "adj. 众所周知的"}}}}}, cfg())
	known, _ = s.GetItemByExpression("en", "well-known")
	if string(known.Status) != "mastered" || known.Meaning != "adj. 众所周知的" {
		t.Fatalf("merge should fill meaning but keep mastered: %+v", known)
	}

	// 不会进入学习队列
	sess, _ := s.Session(DefaultSettings(), s.Today())
	for _, si := range sess.Items {
		if si.ID == newID || si.ID == id {
			t.Fatalf("mastered item should not be in session")
		}
	}

	if _, _, err := s.MarkMastered("en", "  "); !errors.Is(err, ErrInvalid) {
		t.Fatalf("blank expression should be invalid: %v", err)
	}
}

func cfg() sched.Config { return sched.DefaultConfig() }
