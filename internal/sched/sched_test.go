package sched

import (
	"testing"
	"time"
)

var day = time.Date(2025, 12, 29, 10, 0, 0, 0, time.Local)

func TestNewItemFirstKnow(t *testing.T) {
	c := DefaultConfig()
	s := c.NewState()
	next := c.Apply(s, GradeKnow, day)
	if next.Status != StatusLearning || next.Interval != 1 || next.Repetitions != 1 {
		t.Fatalf("got %+v", next)
	}
	if got := c.Due(next, day); got != "2025-12-30" {
		t.Fatalf("due = %s", got)
	}
}

func TestIntervalGrowth(t *testing.T) {
	c := DefaultConfig()
	s := c.NewState()
	s = c.Apply(s, GradeKnow, day) // 1
	if s.Interval != 1 {
		t.Fatalf("want 1, got %d", s.Interval)
	}
	s = c.Apply(s, GradeKnow, day) // 2.6*2 = 5.2 → 5
	if s.Interval != 5 {
		t.Fatalf("want 5, got %d", s.Interval)
	}
	s = c.Apply(s, GradeKnow, day) // 5*2.7 = 13.5 → 14
	if s.Interval != 14 {
		t.Fatalf("want 14, got %d", s.Interval)
	}
	if s.Ease > c.MaxEase {
		t.Fatalf("ease exceeded max: %v", s.Ease)
	}
}

func TestUnknownResets(t *testing.T) {
	c := DefaultConfig()
	s := c.NewState()
	s = c.Apply(s, GradeKnow, day)
	s = c.Apply(s, GradeKnow, day)
	easeBefore := s.Ease
	s = c.Apply(s, GradeUnknown, day)
	if s.Repetitions != 0 || s.Interval != 0 || s.Lapses != 1 {
		t.Fatalf("got %+v", s)
	}
	if s.Ease >= easeBefore {
		t.Fatalf("ease should drop: %v -> %v", easeBefore, s.Ease)
	}
	if got := c.Due(s, day); got != "2025-12-29" {
		t.Fatalf("unknown should be due today, got %s", got)
	}
	// 再答一次「认识」→ 明天
	s = c.Apply(s, GradeKnow, day)
	if s.Interval != 1 {
		t.Fatalf("want 1 after lapse, got %d", s.Interval)
	}
}

func TestFuzzyBetweenUnknownAndKnow(t *testing.T) {
	c := DefaultConfig()
	s := c.NewState()
	s = c.Apply(s, GradeKnow, day)
	s = c.Apply(s, GradeKnow, day)
	s = c.Apply(s, GradeKnow, day) // interval 14
	fz := c.Apply(s, GradeFuzzy, day)
	kn := c.Apply(s, GradeKnow, day)
	if fz.Interval >= kn.Interval {
		t.Fatalf("fuzzy %d should be < know %d", fz.Interval, kn.Interval)
	}
	if fz.Interval < s.Interval {
		t.Fatalf("fuzzy %d should not be below previous %d", fz.Interval, s.Interval)
	}
	if fz.Repetitions != s.Repetitions+1 {
		t.Fatalf("fuzzy counts as a successful repetition")
	}
}

func TestEaseClamp(t *testing.T) {
	c := DefaultConfig()
	s := c.NewState()
	for i := 0; i < 50; i++ {
		s = c.Apply(s, GradeKnow, day)
	}
	if s.Ease != c.MaxEase {
		t.Fatalf("want max ease %v, got %v", c.MaxEase, s.Ease)
	}
	if s.Interval > c.MaxInterval {
		t.Fatalf("interval %d exceeded max %d", s.Interval, c.MaxInterval)
	}
	for i := 0; i < 50; i++ {
		s = c.Apply(s, GradeUnknown, day)
	}
	if s.Ease != c.MinEase {
		t.Fatalf("want min ease %v, got %v", c.MinEase, s.Ease)
	}
}

func TestPreviewAndLabels(t *testing.T) {
	c := DefaultConfig()
	p := c.Preview(c.NewState(), day)
	if p.Know != "明天" || p.Unknown != "今天再练" || p.Fuzzy == "" {
		t.Fatalf("got %+v", p)
	}
	cases := map[int]string{0: "今天再练", 1: "明天", 7: "7 天后", 30: "约 1 个月后", 400: "约 1.1 年后"}
	for in, want := range cases {
		if got := IntervalLabel(in); got != want {
			t.Errorf("label(%d) = %q, want %q", in, got, want)
		}
	}
	if Strength(0) != 0 || Strength(60) < 0.6 || Strength(180) < 0.9 {
		t.Fatalf("strength curve unexpected")
	}
	if r := Retention(10, 10); r < 0.85 || r > 0.95 {
		t.Fatalf("retention at due date should be ~90%%, got %v", r)
	}
	if Retention(10, 30) >= Retention(10, 10) {
		t.Fatalf("forgetting curve must be monotonic")
	}
}
