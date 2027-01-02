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
}

// 学习日从凌晨 4 点开始：到期日按学习日算，而不是按自然日。
func TestDayStartsAtFour(t *testing.T) {
	c := DefaultConfig()
	night := time.Date(2025, 12, 30, 2, 0, 0, 0, time.Local) // 凌晨 2 点
	if DayOf(night.Add(-time.Minute)) != "2025-12-29" || DayOf(night.Add(2*time.Hour)) != "2025-12-30" {
		t.Fatalf("day boundary should be 04:00: %s / %s", DayOf(night.Add(-time.Minute)), DayOf(night.Add(2*time.Hour)))
	}
	next := c.Apply(c.NewState(), GradeKnow, night)
	if got := c.Due(next, night); got != "2025-12-30" {
		t.Fatalf("due should be learning day + 1, got %s", got)
	}
	if s := DayStart("2025-12-29", time.Local); s.Hour() != 4 || s.Format(DateLayout) != "2025-12-29" {
		t.Fatalf("DayStart = %v", s)
	}
}

// 当天再练的间隔：把长期算法的规则套到当天的队列上。数值与服务端返回给前端的 gap 一致。
func TestRequeueGap(t *testing.T) {
	cases := []struct {
		name          string
		grade         Grade
		origin        int // 进入当天时的长期间隔
		ease          float64
		remain, steps int // 今天还要答对几次；RelearnSteps
		want          int
	}{
		{"新词不认识 → 最短间隔", GradeUnknown, 0, 2.5, 2, 2, 2},
		{"第一次答对", GradeKnow, 0, 2.5, 1, 2, 6},
		{"模糊 = 认识 × fuzzy_factor", GradeFuzzy, 0, 2.5, 1, 2, 3},
		{"模糊且还剩 2 次", GradeFuzzy, 0, 2.5, 2, 2, 3},
		{"成熟词（60 天）不认识：× (1 + 持久度)", GradeUnknown, 60, 2.3, 2, 2, 3},
		{"成熟词第一次答对", GradeKnow, 60, 2.3, 1, 2, 10},
		{"再答对一次 → × EF", GradeKnow, 0, 2.3, 1, 3, 14},
		{"第三次答对 → × EF²，四舍五入", GradeKnow, 0, 2.5, 1, 4, 38},
	}
	for _, tc := range cases {
		cfg := DefaultConfig()
		cfg.RelearnSteps = tc.steps
		if got := RequeueGap(tc.grade, tc.origin, tc.ease, tc.remain, cfg); got != tc.want {
			t.Errorf("%s: got %d, want %d", tc.name, got, tc.want)
		}
	}
}
