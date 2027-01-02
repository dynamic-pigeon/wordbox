// Package mcp 把 ai.Backend 暴露成 MCP 工具。
//
// 同一份工具定义用在两处：服务端 /mcp（直接落在本地词库）和 wordbox mcp（stdio 代理，经 HTTP 调远端）。
// 刻意没有复习（review）工具：AI 不能替用户复习。
package mcp

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"wordbox/internal/ai"
	"wordbox/internal/sched"
	"wordbox/internal/store"
)

const instructions = "wordbox：翻译时顺手把值得学的单词 / 搭配 / 句式记进词库，供用户按遗忘曲线复习。" +
	"记什么、记多少以 get_prefs 返回的偏好为准，每次只记用户明确表达过的偏好。" +
	"写入前逐条自检：每个表达必须真的出现在它所属的那句话里。" +
	"不要替用户复习，也不要删除或导出数据，除非用户明确要求。"

// NewServer 创建带全部工具的 MCP server。
func NewServer(backend ai.Backend, version string) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "wordbox", Version: version}, &mcp.ServerOptions{Instructions: instructions})
	registerTools(s, backend)
	return s
}

// ServeStdio 通过 stdin/stdout 提供 MCP（给 pi / Claude Desktop 等客户端用 stdio 启动）。阻塞到 stdin 关闭。
//
// stdin 遇到 EOF 后会稍等片刻再结束会话：MCP 客户端会一直开着 stdin，但 `printf … | wordbox mcp`
// 这种一次性调用会立刻 EOF，不等一下响应还没写回会话就被关了。
func ServeStdio(ctx context.Context, backend ai.Backend, version string) error {
	t := &mcp.IOTransport{
		Reader: readCloser{&delayedEOFReader{r: os.Stdin, delay: 300 * time.Millisecond}},
		Writer: writeCloser{os.Stdout},
	}
	ss, err := NewServer(backend, version).Connect(ctx, t, nil)
	if err != nil {
		return err
	}
	return ss.Wait()
}

type delayedEOFReader struct {
	r     io.Reader
	delay time.Duration
}

func (d *delayedEOFReader) Read(p []byte) (int, error) {
	n, err := d.r.Read(p)
	if err == io.EOF {
		time.Sleep(d.delay)
	}
	return n, err
}

type readCloser struct{ io.Reader }

func (readCloser) Close() error { return nil }

type writeCloser struct{ io.Writer }

func (writeCloser) Close() error { return nil }

func text(s string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: s}}}
}

// ---------- 输入类型（jsonschema tag 会成为工具 schema 里的字段说明） ----------

type itemIn struct {
	Type       string `json:"type" jsonschema:"word（单词）| phrase（搭配、短语）| pattern（可复用句式，用 ... 或 sb/sth 占位）"`
	Expression string `json:"expression" jsonschema:"表达本身：单词记原形；搭配记基础形式；句式用 ... 占位，不带句末标点"`
	Meaning    string `json:"meaning" jsonschema:"简洁中文释义，以词性开头，只给句中用到的义项"`
	IPA        string `json:"ipa,omitempty" jsonschema:"仅 word 需要，美式 IPA 如 /rɪˈzɪliənt/；不确定就不填"`
	Note       string `json:"note,omitempty" jsonschema:"用法要点、语域、句中形式（如 句中形式：took）；一两句即可"`
	Tags       string `json:"tags,omitempty" jsonschema:"话题标签，逗号分隔，0~3 个"`
	Match      string `json:"match,omitempty" jsonschema:"表达在这句里的实际形式（take ... into account → took ... into account）；表达本身在句中找不到时才需要"`
	Force      bool   `json:"force,omitempty" jsonschema:"确定来自这句、但 match 也写不出连续文字时，跳过该条的取自原句校验"`
}

type sentenceIn struct {
	Text        string   `json:"text" jsonschema:"用户的原句，原样照抄，不改写；用户只让记一个词而没有原句时省略"`
	Translation string   `json:"translation,omitempty" jsonschema:"这一句的译文"`
	Source      string   `json:"source,omitempty" jsonschema:"出处（书名 / 文章名 / 链接标题），不知道就省略"`
	Items       []itemIn `json:"items" jsonschema:"只从这一句里提取的词条；没有值得记的就给空数组"`
}

type addIn struct {
	Sentences []sentenceIn `json:"sentences" jsonschema:"一句一个对象，各句的 items 各归各的；不要把所有词条堆进一个 items"`
	Strict    *bool        `json:"strict,omitempty" jsonschema:"有表达在原句里找不到时整批拒绝（默认 true）。只在确定要跳过自检时设为 false"`
	Force     bool         `json:"force,omitempty" jsonschema:"跳过全部条目的取自原句校验；兜底用，不要拿来绕过自检"`
}

type listIn struct {
	Q      string `json:"q,omitempty" jsonschema:"关键词，匹配表达 / 释义 / 备注 / 标签"`
	Type   string `json:"type,omitempty" jsonschema:"word | phrase | pattern，留空为全部"`
	Status string `json:"status,omitempty" jsonschema:"new（未学）| learning（学习中）| mastered（已掌握），留空为全部"`
	Sort   string `json:"sort,omitempty" jsonschema:"created（默认）| updated | due | expression | ease | interval"`
	Limit  int    `json:"limit,omitempty" jsonschema:"最多返回条数，默认 50，最大 1000"`
}

type lookupIn struct {
	Expression string `json:"expression" jsonschema:"要查的表达（按原形 / 基础形式）"`
	Lang       string `json:"lang,omitempty" jsonschema:"语言，默认 en"`
}

type updatePrefsIn struct {
	Difficulty     string   `json:"difficulty,omitempty" jsonschema:"难度门槛，如 \"考研\"；用户说太难 / 太简单时更新"`
	Goal           string   `json:"goal,omitempty" jsonschema:"学习目标，如 \"雅思 7 分\""`
	MaxPerSentence *int     `json:"max_per_sentence,omitempty" jsonschema:"每句最多记录条数（>0）"`
	AutoRecord     *bool    `json:"auto_record,omitempty" jsonschema:"翻译后是否自动记录"`
	Focus          []string `json:"focus,omitempty" jsonschema:"重点类型，按优先级排列，覆盖整个列表，如 [\"phrase\",\"pattern\",\"word\"]"`
	AddFocus       []string `json:"add_focus,omitempty" jsonschema:"追加重点类型"`
	Topics         []string `json:"topics,omitempty" jsonschema:"感兴趣的话题，覆盖整个列表"`
	AddTopic       []string `json:"add_topic,omitempty" jsonschema:"追加话题"`
	RemoveTopic    []string `json:"remove_topic,omitempty" jsonschema:"移除话题"`
	Avoid          []string `json:"avoid,omitempty" jsonschema:"不记录的类别 / 话题，覆盖整个列表"`
	AddAvoid       []string `json:"add_avoid,omitempty" jsonschema:"追加不记录的类别"`
	Note           string   `json:"note,omitempty" jsonschema:"追加一条备注：用户原话或概括；同类反馈出现两次以上再提炼成其它字段"`
	Onboarded      *bool    `json:"onboarded,omitempty" jsonschema:"已经问过用户学习目标时设为 true"`
}

type masterIn struct {
	Expressions []string `json:"expressions" jsonschema:"要标记的表达（原形 / 基础形式）"`
	Lang        string   `json:"lang,omitempty" jsonschema:"语言，默认 en"`
	Undo        bool     `json:"undo,omitempty" jsonschema:"true = 撤销：恢复为学习中"`
}

type deleteIn struct {
	Expressions []string `json:"expressions" jsonschema:"要删除的表达"`
	Lang        string   `json:"lang,omitempty" jsonschema:"语言，默认 en"`
}

type deleteExampleIn struct {
	Expression string `json:"expression" jsonschema:"词条的表达"`
	Lang       string `json:"lang,omitempty" jsonschema:"语言，默认 en"`
	N          int    `json:"n,omitempty" jsonschema:"要删除的例句序号（从 1 起，按 lookup 返回的 examples 顺序）"`
	All        bool   `json:"all,omitempty" jsonschema:"删除该词条的全部例句"`
}

func registerTools(s *mcp.Server, b ai.Backend) {
	mcp.AddTool(s, &mcp.Tool{
		Name: "add", Description: "写入一句话或多句话，以及从各自句子里提取出的词条（单词 / 搭配 / 句式）。已存在的表达会合并并追加例句。",
		Annotations: &mcp.ToolAnnotations{IdempotentHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in addIn) (*mcp.CallToolResult, any, error) {
		p := store.Payload{}
		for _, sn := range in.Sentences {
			pk := store.SentencePack{Text: sn.Text, Translation: sn.Translation, Source: sn.Source, Items: []store.ItemInput{}}
			for _, it := range sn.Items {
				pk.Items = append(pk.Items, store.ItemInput{
					Type: it.Type, Expression: it.Expression, Meaning: it.Meaning, IPA: it.IPA, Note: it.Note, Tags: it.Tags, Match: it.Match, Force: it.Force,
				})
			}
			p.Sentences = append(p.Sentences, pk)
		}
		opts := ai.AddOptions{Force: in.Force, Strict: in.Strict == nil || *in.Strict}
		res, err := b.Add(p, opts)
		if err != nil {
			return nil, nil, err
		}
		return text(summarizeAdd(res)), addOut{Summary: summarizeAdd(res), Result: res}, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name: "due", Description: "今日复习任务摘要：要复习多少、要学多少新词、连续打卡天数。只看不练，提醒用户打开 Web 应用复习。",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ map[string]any) (*mcp.CallToolResult, any, error) {
		d, err := b.Due()
		if err != nil {
			return nil, nil, err
		}
		return text(summarizeDue(d)), d, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name: "list", Description: "浏览 / 搜索词库里的词条。",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in listIn) (*mcp.CallToolResult, any, error) {
		if in.Limit <= 0 {
			in.Limit = 50
		}
		res, err := b.List(store.ItemFilter{Q: in.Q, Type: in.Type, Status: in.Status, Sort: in.Sort, Limit: in.Limit})
		if err != nil {
			return nil, nil, err
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "共 %d 条", res.Total)
		for _, it := range res.Items {
			fmt.Fprintf(&sb, "\n  #%-4d %-7s %-36s %s  [%s]", it.ID, it.Type, it.Expression, it.Meaning, statusName(it.Status))
		}
		if len(res.Items) == 0 {
			sb.WriteString("\n  （没有匹配的词条）")
		}
		return text(sb.String()), res, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name: "lookup", Description: "按表达精确查一个词条，含释义、例句（按顺序编号）和最近复习记录。提交前可用来确认词库里是否已收录。",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in lookupIn) (*mcp.CallToolResult, any, error) {
		res, err := b.Lookup(in.Expression, in.Lang)
		if err != nil {
			return nil, nil, err
		}
		return text(renderItem(res.Item, true)), res, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name: "get_prefs", Description: "读取用户的记录偏好：难度门槛、每句上限、重点类型、话题、不记录的类别等。本次会话第一次记录前先读一次。",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ map[string]any) (*mcp.CallToolResult, any, error) {
		p, err := b.GetPrefs()
		if err != nil {
			return nil, nil, err
		}
		return text(renderPrefs(p)), p, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name: "update_prefs", Description: "更新记录偏好。只传用户这次明确表达过的字段；没传的字段保持不变。",
		Annotations: &mcp.ToolAnnotations{IdempotentHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in updatePrefsIn) (*mcp.CallToolResult, any, error) {
		patch := store.PrefPatch{
			MaxPerSentence: in.MaxPerSentence, AutoRecord: in.AutoRecord, Onboarded: in.Onboarded,
			Focus: in.Focus, AddFocus: in.AddFocus, Topics: in.Topics, AddTopic: in.AddTopic, RemoveTopic: in.RemoveTopic, Avoid: in.Avoid, AddAvoid: in.AddAvoid,
			Note: in.Note,
		}
		if in.Difficulty != "" {
			patch.Difficulty = &in.Difficulty
		}
		if in.Goal != "" {
			patch.Goal = &in.Goal
		}
		res, err := b.PatchPrefs(patch)
		if err != nil {
			return nil, nil, err
		}
		var head string
		if len(res.Changed) == 0 {
			head = "没有要修改的字段。"
		} else {
			head = "✅ 已更新偏好：" + strings.Join(res.Changed, ", ")
		}
		return text(head + "\n" + renderPrefs(res.Preferences)), res, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name: "master", Description: "把表达标记为已掌握：以后再提交它只会合并、不会变成新词（用户说\"这我早会了 / 太简单\"时用）。undo=true 撤销。",
		Annotations: &mcp.ToolAnnotations{IdempotentHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in masterIn) (*mcp.CallToolResult, any, error) {
		results, err := b.Master(in.Expressions, in.Lang, in.Undo)
		if err != nil {
			return nil, nil, err
		}
		var sb strings.Builder
		for _, r := range results {
			switch r.Action {
			case "added":
				fmt.Fprintf(&sb, "★ %s 已标记为已掌握（新建 #%d）\n", r.Expression, r.ID)
			case "updated":
				fmt.Fprintf(&sb, "★ %s 已标记为已掌握\n", r.Expression)
			case "already":
				fmt.Fprintf(&sb, "= %s 本来就是已掌握\n", r.Expression)
			case "restored":
				fmt.Fprintf(&sb, "↩ %s 已恢复为学习中\n", r.Expression)
			default:
				fmt.Fprintf(&sb, "? %s（词库中没有）\n", r.Expression)
			}
		}
		return text(strings.TrimRight(sb.String(), "\n")), map[string]any{"results": results}, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name: "delete", Description: "按表达删除词条（连带它的例句关联和复习记录）。用户说\"这个词记错了 / 删掉这个词\"时用。",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: boolPtr(true), IdempotentHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in deleteIn) (*mcp.CallToolResult, any, error) {
		res, err := b.Delete(in.Expressions, in.Lang)
		if err != nil {
			return nil, nil, err
		}
		return text(summarizeDelete(res)), res, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name: "delete_example", Description: "删除某词条的一条例句（用户说\"这个词的例句不对\"时用）。n 是 lookup 返回的 examples 序号（从 1 起）；all=true 删全部。",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: boolPtr(true), IdempotentHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in deleteExampleIn) (*mcp.CallToolResult, any, error) {
		res, err := b.DeleteExample(in.Expression, in.Lang, in.N, in.All)
		if err != nil {
			return nil, nil, err
		}
		var sb strings.Builder
		if in.All {
			fmt.Fprintf(&sb, "🗑 %s 已删除全部 %d 条例句", res.Expression, len(res.Deleted))
		} else {
			fmt.Fprintf(&sb, "🗑 %s 已删除第 %d 条例句", res.Expression, in.N)
		}
		if res.Remaining > 0 {
			fmt.Fprintf(&sb, "，还剩 %d 条", res.Remaining)
		}
		return text(sb.String()), res, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name: "stats", Description: "词库统计：总数、按类型 / 状态分布、复习次数、连续打卡。",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ map[string]any) (*mcp.CallToolResult, any, error) {
		st, err := b.Stats()
		if err != nil {
			return nil, nil, err
		}
		d := st.Dashboard
		return text(fmt.Sprintf("词库 %d（单词 %d · 搭配 %d · 句式 %d）\n未学习 %d · 学习中 %d（成熟 %d / 年轻 %d）· 已掌握 %d\n复习总次数 %d · 连续打卡 %d 天",
			d.Total, st.ByType["word"], st.ByType["phrase"], st.ByType["pattern"],
			d.New, d.Learning, st.Mature, st.Young, d.Mastered, st.TotalReviews, d.Streak)), st, nil
	})
}

type addOut struct {
	Summary string           `json:"summary"`
	Result  *store.AddResult `json:"result"`
}

func boolPtr(b bool) *bool { return &b }

// ---------- 文本渲染 ----------

func summarizeAdd(res *store.AddResult) string {
	if len(res.Entries) == 0 {
		return "没有需要记录的表达。"
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "📚 已收录 %d 条（新增 %d，合并 %d）：", len(res.Entries), len(res.Added), len(res.Merged))
	for i, e := range res.Entries {
		if i > 0 {
			sb.WriteString(" · ")
		}
		mark := ""
		if e.Action == "merged" {
			mark = "~"
		}
		sb.WriteString(mark + e.Expression)
	}
	if len(res.Merged) > 0 {
		sb.WriteString("\n  （~ 表示词库中已存在，已补充例句 / 释义）")
	}
	if len(res.Forced) > 0 {
		sb.WriteString("\n  ⚡ 未校验直接写入（force）：" + strings.Join(res.Forced, " · "))
	}
	if len(res.Warnings) > 0 {
		sb.WriteString("\n  ⚠ 原句里找不到（已按宽松模式写入，请核对）：")
		for _, w := range res.Warnings {
			sb.WriteString("\n    ✗ " + w)
		}
	}
	return sb.String()
}

func summarizeDue(d *ai.Due) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "📅 %s\n  今日队列  复习 %d + 新词 %d", d.Today, d.Reviews, d.New)
	if d.DailyTotal > 0 {
		fmt.Fprintf(&sb, "（今日额度 %d / %d）", d.DailyTotal-d.LeftToday, d.DailyTotal)
	}
	fmt.Fprintf(&sb, "\n  今日已学 %d · 连续打卡 %d 天 · 学习中 %d · 已掌握 %d · 未学 %d",
		d.DoneToday, d.Streak, d.Learning, d.Mastered, d.Unlearned)
	if d.Reviews+d.New > 0 {
		sb.WriteString("\n  提示用户打开 wordbox 开始复习。")
	}
	return sb.String()
}

func summarizeDelete(res *ai.DeleteResult) string {
	var parts []string
	for _, d := range res.Deleted {
		parts = append(parts, fmt.Sprintf(" #%d %s", d.ID, d.Expression))
	}
	var sb strings.Builder
	if len(res.Deleted) > 0 {
		sb.WriteString("🗑 已删除：" + strings.Join(parts, " · "))
	}
	if len(res.Missing) > 0 {
		if sb.Len() > 0 {
			sb.WriteString("\n")
		}
		sb.WriteString("? 词库中没有：" + strings.Join(res.Missing, " · "))
	}
	return sb.String()
}

func renderItem(it *store.Item, withLogs bool) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "#%d  %s  %s  —  %s  [%s]", it.ID, it.Type, it.Expression, it.Meaning, statusName(it.Status))
	if it.IPA != "" {
		sb.WriteString("  " + it.IPA)
	}
	if it.Note != "" {
		sb.WriteString("\n  备注：" + it.Note)
	}
	if len(it.Examples) > 0 {
		sb.WriteString("\n  例句：")
		for i, ex := range it.Examples {
			fmt.Fprintf(&sb, "\n    %d. %s", i+1, ex.Text)
			if ex.Translation != "" {
				sb.WriteString("\n       " + ex.Translation)
			}
		}
	}
	if withLogs && it.ReviewCount > 0 {
		fmt.Fprintf(&sb, "\n  复习 %d 次 · 间隔 %d 天 · 下次 %s", it.ReviewCount, it.Interval, it.Due)
	}
	return sb.String()
}

func statusName(s sched.Status) string {
	switch s {
	case "new":
		return "未学"
	case "learning":
		return "学习中"
	case "mastered":
		return "已掌握"
	}
	return string(s)
}

func renderPrefs(p store.Preferences) string {
	yesno := map[bool]string{true: "是", false: "否"}
	focus := make([]string, len(p.Focus))
	for i, f := range p.Focus {
		focus[i] = map[string]string{"word": "单词", "phrase": "搭配", "pattern": "句式"}[f]
		if focus[i] == "" {
			focus[i] = f
		}
	}
	or := func(s string) string {
		if strings.TrimSpace(s) == "" {
			return "（未设置）"
		}
		return s
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "🎯 记录偏好\n  自动记录  %s\n  难度门槛  %s\n  学习目标  %s\n  每句上限  %d\n  重点      %s\n  话题      %s\n  不记录    %s\n  已引导    %s",
		yesno[p.AutoRecord], p.Difficulty, or(p.Goal), p.MaxPerSentence, strings.Join(focus, " > "),
		or(strings.Join(p.Topics, ", ")), or(strings.Join(p.Avoid, ", ")), yesno[p.Onboarded])
	if len(p.Notes) > 0 {
		sb.WriteString("\n  备注：")
		for _, n := range p.Notes {
			fmt.Fprintf(&sb, "\n   - [%s] %s", n.At, n.Text)
		}
	}
	return sb.String()
}
