// Package sched 实现遗忘曲线复习算法。
//
// 算法以 SuperMemo-2 为核心（默默背单词同样基于 SM-2 改良），
// 并按默默背单词的交互习惯做了调整：
//  1. 三档评价：不认识（忘记）/ 模糊 / 认识；
//  2. 「模糊」给出发力更温和的间隔（不会比上次更短，也不会超过「认识」）；
//  3. 「不认识」清零连续次数；
//  4. 当天第一次出现的评价决定长期间隔；「模糊」「不认识」当天必须再出现，
//     再次出现时的评价只影响当天，不改长期间隔（见 store.Review 与 RelearnSteps）。
package sched

import (
	"fmt"
	"math"
	"time"
)

// Grade 一次复习的评价。
type Grade string

const (
	GradeUnknown Grade = "unknown" // 不认识
	GradeFuzzy   Grade = "fuzzy"   // 模糊
	GradeKnow    Grade = "know"    // 认识
)

// ValidGrade 判断评价是否合法。
func ValidGrade(g Grade) bool {
	return g == GradeUnknown || g == GradeFuzzy || g == GradeKnow
}

// Status 词条的学习状态。
type Status string

const (
	StatusNew      Status = "new"      // 未学习
	StatusLearning Status = "learning" // 学习中（参与排程）
	StatusMastered Status = "mastered" // 已掌握（不再排程）
)

// DateLayout 是 due 字段的日期格式。
const DateLayout = "2006-01-02"

// DayStartHour 学习日的起点（本地时间，小时）：凌晨 4 点之前算前一天的学习日。
const DayStartHour = 4

// DayOf 返回 t 所在学习日的日期键（YYYY-MM-DD）。学习日从当天 DayStartHour 点到次日该时刻。
func DayOf(t time.Time) string {
	return t.Add(-time.Duration(DayStartHour) * time.Hour).Format(DateLayout)
}

// DayStart 返回学习日 day 的起点时刻（当天 DayStartHour 点，loc 时区）；day 不是合法日期时返回零值。
func DayStart(day string, loc *time.Location) time.Time {
	t, err := time.ParseInLocation(DateLayout, day, loc)
	if err != nil {
		return time.Time{}
	}
	return t.Add(time.Duration(DayStartHour) * time.Hour)
}

func addDays(day string, n int) string {
	t, err := time.ParseInLocation(DateLayout, day, time.Local)
	if err != nil {
		return day
	}
	return t.AddDate(0, 0, n).Format(DateLayout)
}

// Config 算法参数。
type Config struct {
	DefaultEase   float64 `json:"default_ease"`   // 初始难度因子
	MinEase       float64 `json:"min_ease"`       // 难度下限
	MaxEase       float64 `json:"max_ease"`       // 难度上限
	FirstInterval int     `json:"first_interval"` // 第一次「认识」后的间隔（天）
	SecondFactor  float64 `json:"second_factor"`  // 第二次间隔 = EF × 该系数
	FuzzyFactor   float64 `json:"fuzzy_factor"`   // 「模糊」相对「认识」的间隔比例
	MaxInterval   int     `json:"max_interval"`   // 最长间隔（天）
	RelearnSteps  int     `json:"relearn_steps"`  // 「不认识」后当天需再答对几次才不再出现
}

// DefaultConfig 默认参数。
func DefaultConfig() Config {
	return Config{
		DefaultEase:   2.5,
		MinEase:       1.3,
		MaxEase:       3.0,
		FirstInterval: 1,
		SecondFactor:  2.0,
		FuzzyFactor:   0.5,
		MaxInterval:   365,
		RelearnSteps:  2,
	}
}

// Normalized 返回补齐默认值后的参数。
func (c Config) Normalized() Config { return c.normalized() }

func (c Config) normalized() Config {
	d := DefaultConfig()
	if c.DefaultEase <= 0 {
		c.DefaultEase = d.DefaultEase
	}
	if c.MinEase <= 0 {
		c.MinEase = d.MinEase
	}
	if c.MaxEase <= 0 || c.MaxEase < c.MinEase {
		c.MaxEase = d.MaxEase
	}
	if c.FirstInterval <= 0 {
		c.FirstInterval = d.FirstInterval
	}
	if c.SecondFactor <= 0 {
		c.SecondFactor = d.SecondFactor
	}
	if c.FuzzyFactor <= 0 || c.FuzzyFactor > 1 {
		c.FuzzyFactor = d.FuzzyFactor
	}
	if c.MaxInterval <= 0 {
		c.MaxInterval = d.MaxInterval
	}
	if c.RelearnSteps <= 0 {
		c.RelearnSteps = d.RelearnSteps
	}
	return c
}

// State 词条的排程状态。
type State struct {
	Status      Status  `json:"status"`
	Ease        float64 `json:"ease"`
	Interval    int     `json:"interval"`
	Repetitions int     `json:"repetitions"`
	Lapses      int     `json:"lapses"`
}

// NewState 返回一个新词的初始状态。
func (c Config) NewState() State {
	return State{Status: StatusNew, Ease: c.normalized().DefaultEase}
}

func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// Apply 根据评价计算下一状态。
func (c Config) Apply(s State, g Grade, now time.Time) State {
	c = c.normalized()
	next := s
	next.Status = StatusLearning
	switch g {
	case GradeKnow:
		next.Ease = clamp(s.Ease+0.10, c.MinEase, c.MaxEase)
		next.Interval = c.intervalFor(s.Ease, s.Interval, s.Repetitions, 1)
		next.Repetitions = s.Repetitions + 1
	case GradeFuzzy:
		next.Ease = clamp(s.Ease-0.15, c.MinEase, c.MaxEase)
		iv := c.intervalFor(s.Ease, s.Interval, s.Repetitions, c.FuzzyFactor)
		if s.Repetitions >= 2 && iv < s.Interval {
			iv = s.Interval
		}
		next.Interval = iv
		next.Repetitions = s.Repetitions + 1
	default: // GradeUnknown
		next.Ease = clamp(s.Ease-0.20, c.MinEase, c.MaxEase)
		next.Interval = 0
		next.Repetitions = 0
		next.Lapses = s.Lapses + 1
	}
	return next
}

func (c Config) intervalFor(ease float64, prevInterval, reps int, factor float64) int {
	var iv float64
	switch {
	case reps == 0:
		iv = float64(c.FirstInterval)
	case reps == 1:
		iv = ease * c.SecondFactor * factor
		if iv < 2 {
			iv = 2
		}
	default:
		iv = float64(prevInterval) * ease * factor
	}
	r := int(math.Round(iv))
	if r < 1 {
		r = 1
	}
	if c.MaxInterval > 0 && r > c.MaxInterval {
		r = c.MaxInterval
	}
	return r
}

// Due 计算下次复习日期（以 now 所在的学习日为基准）；Interval 为 0 表示当天再练。
func (c Config) Due(after State, now time.Time) string {
	day := DayOf(now)
	if after.Interval <= 0 {
		return day
	}
	return addDays(day, after.Interval)
}

// Preview 三个按钮上的间隔预览。
type Preview struct {
	Know    string `json:"know"`
	Fuzzy   string `json:"fuzzy"`
	Unknown string `json:"unknown"`
}

// Preview 生成按钮文案。
func (c Config) Preview(s State, now time.Time) Preview {
	return Preview{
		Know:    IntervalLabel(c.Apply(s, GradeKnow, now).Interval),
		Fuzzy:   IntervalLabel(c.Apply(s, GradeFuzzy, now).Interval),
		Unknown: IntervalLabel(0),
	}
}

// IntervalLabel 把间隔天数变成人类可读文案。
func IntervalLabel(days int) string {
	switch {
	case days <= 0:
		return "今天再练"
	case days == 1:
		return "明天"
	case days < 30:
		return fmt.Sprintf("%d 天后", days)
	case days < 330:
		return fmt.Sprintf("约 %d 个月后", int(math.Round(float64(days)/30)))
	default:
		return fmt.Sprintf("约 %.1f 年后", float64(days)/365)
	}
}

// 当天再练的间隔（单位：中间隔几张别的词）。
const (
	RequeueMinGap   = 2 // 「不认识」后：回到最短间隔
	RequeueFirstGap = 6 // 还要再答对时的第一次间隔，之后每次 × EF
)

// Strength 「记忆持久度」0~1：随间隔指数增长，60 天约 63%，半年约 95%。
func Strength(interval int) float64 {
	return 1 - math.Exp(-float64(interval)/60)
}

// RequeueGap 算出一张当天还要再来的卡片该插回队列的什么位置（单位：中间隔几张别的词）。
// 把长期算法（Apply）的规则原样套到当天的队列上：
//
//   - 不认识 → 回到最短间隔（长期算法里 interval 清零、今天再练）；
//   - 认识但还剩次数 → 第一次 RequeueFirstGap（相当于 FirstInterval），之后每次 × EF（相当于 interval × ease）；
//   - 模糊 → 认识的间隔 × FuzzyFactor（和长期算法一致）；
//   - 整体 × (1 + 记忆持久度)：长期记忆越牢的词重学越快，当天盯得越松。
//
// g 是这次的评价，originInterval 是进入当天时的长期间隔（答错会把 interval 清零，所以要单独给），
// ease / remainToday 是评价之后的难度因子和今天还要答对几次。
func RequeueGap(g Grade, originInterval int, ease float64, remainToday int, cfg Config) int {
	c := cfg.Normalized()
	scale := 1 + Strength(originInterval)
	correct := max(0, c.RelearnSteps-remainToday) // 今天已答对几次
	know := float64(RequeueFirstGap) * scale * math.Pow(ease, float64(max(0, correct-1)))
	var gap float64
	switch g {
	case GradeUnknown:
		gap = float64(RequeueMinGap) * scale
	case GradeFuzzy:
		gap = know * c.FuzzyFactor
	default:
		gap = know
	}
	return max(1, int(math.Round(gap)))
}
