// Package ai 定义"AI 往词库里记东西"需要的全部操作。
//
// REST 接口（internal/api）在服务端直接实现 Backend；stdio 代理（wordbox mcp）用 internal/client
// 通过 HTTP 调用远端服务实现同一个接口；MCP 工具（internal/mcp）只认 Backend。
// 刻意不包含复习（review）：AI 不能替用户复习。
package ai

import (
	"fmt"

	"wordbox/internal/store"
)

// AddOptions 写入词条时的校验选项。
type AddOptions struct {
	Strict bool // 有表达在原句里找不到时整批拒绝
	Force  bool // 全部跳过"取自原句"校验（单条的 force 仍按条生效）
}

// ValidationError 严格模式下有表达在原句里找不到；Warnings 列出了是哪些。
type ValidationError struct {
	Warnings []string
}

func (e *ValidationError) Error() string {
	return fmt.Sprintf("有 %d 个表达在原句里找不到：%v", len(e.Warnings), e.Warnings)
}

func (e *ValidationError) Unwrap() error { return store.ErrInvalid }

// Due 今日任务的精简摘要（给 AI 看的，不是整个 Dashboard）。
type Due struct {
	Today      string `json:"today"`
	Reviews    int    `json:"reviews"`     // 今天要复习的
	New        int    `json:"new"`         // 今天要学的新词
	Queue      int    `json:"queue"`       // 还剩多少没学
	DoneToday  int    `json:"done_today"`  // 今天已学
	DailyTotal int    `json:"daily_total"` // 每日总量上限，0 = 不限
	LeftToday  int    `json:"left_today"`  // 今天剩余额度，不限时为 -1
	Streak     int    `json:"streak"`      // 连续打卡天数
	Total      int    `json:"total"`
	Learning   int    `json:"learning"`
	Mastered   int    `json:"mastered"`
	Unlearned  int    `json:"unlearned"`
}

// MasterResult 标记 / 撤销已掌握的单条结果。
type MasterResult struct {
	Expression string `json:"expression"`
	Action     string `json:"action"` // added | updated | already | restored | missing
	ID         int64  `json:"id"`
}

// DeletedItem 被删除的词条。
type DeletedItem struct {
	Expression string `json:"expression"`
	ID         int64  `json:"id"`
}

// DeleteResult 按表达批量删除的结果。
type DeleteResult struct {
	Deleted []DeletedItem `json:"deleted"`
	Missing []string      `json:"missing"` // 词库里没有的
}

// ExampleDeleteResult 删除例句的结果。
type ExampleDeleteResult struct {
	Expression string  `json:"expression"`
	Deleted    []int64 `json:"deleted"`   // 被删除的例句 id
	Remaining  int     `json:"remaining"` // 该词条剩余例句数
}

// PrefsUpdate 偏好更新结果。
type PrefsUpdate struct {
	Preferences store.Preferences `json:"preferences"`
	Changed     []string          `json:"changed"` // 实际变化的字段
}

// LookupResult 按表达查到的词条。
type LookupResult struct {
	Item *store.Item       `json:"item"`
	Logs []store.ReviewLog `json:"logs"`
}

// ListResult 词条列表。
type ListResult struct {
	Items  []store.Item `json:"items"`
	Total  int          `json:"total"`
	Q      string       `json:"q"`
	Type   string       `json:"type"`
	Status string       `json:"status"`
}

// Backend 是 AI 记录词汇所需的全部操作。
type Backend interface {
	Add(p store.Payload, opts AddOptions) (*store.AddResult, error)
	Due() (*Due, error)
	List(f store.ItemFilter) (*ListResult, error)
	Lookup(expression, lang string) (*LookupResult, error)
	GetPrefs() (store.Preferences, error)
	PatchPrefs(patch store.PrefPatch) (*PrefsUpdate, error)
	Master(expressions []string, lang string, undo bool) ([]MasterResult, error)
	Delete(expressions []string, lang string) (*DeleteResult, error)
	DeleteExample(expression, lang string, n int, all bool) (*ExampleDeleteResult, error)
	Stats() (*store.Stats, error)
}
