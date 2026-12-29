// Command wordbox 是一个本地词汇库 + 遗忘曲线复习应用。
//
//	wordbox                 启动 Web 应用（默认 http://127.0.0.1:7610；--port / --addr / --host 可改）
//	wordbox add <json>      写入一句话和提取出的单词 / 搭配 / 句式（供 AI skill 调用）
//	wordbox due             查看今日任务
//	wordbox list            浏览词库
//	wordbox prefs           查看 / 更新 AI 的记录偏好（在对话中逐步形成）
//	wordbox master <表达>   标记为已掌握（以后不再作为新词出现）
//	wordbox export/import   导出 / 导入（JSON 完整数据或 CSV）
//	wordbox skill install   安装 pi skill：默认到工作区 ./.agents/skills/wordbox（--scope global 装到 ~/.agents/skills）
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"wordbox"
	"wordbox/internal/api"
	"wordbox/internal/sched"
	"wordbox/internal/store"
	"wordbox/internal/web"
)

var version = "0.1.0"

const usage = `wordbox %s — 本地词汇库 + 遗忘曲线复习

用法: wordbox <命令> [参数]

  serve      启动 Web 应用            --port 7610（0 = 随机） --host 127.0.0.1 --addr host:port  --db <path>  --no-open
  add        写入词条（JSON 来自文件或 stdin）  wordbox add - <<'EOF' ... EOF
             {"sentences": [{"text": 原句, "translation": 译文, "items": [只从这句里提取的词条]}]}
             item 可加 "match": "句中形式"（按它校验、用于高亮）；有把握可 "force": true 跳过校验
             --strict 表达在原句里找不到就拒绝（默认只警告）  --force 全部跳过校验
  due        查看今日任务
  list       浏览词库                 --q 关键词 --type word|phrase|pattern --status new|learning|mastered
  prefs      查看 / 更新记录偏好       wordbox prefs  |  wordbox prefs set --difficulty "考研" --max 4 --note "..."
  master     标记已掌握               wordbox master bailout  [--undo]
  example    查看 / 删除例句           wordbox example list bailout  |  wordbox example rm bailout --n 2 | --all
  rm         删除词条                 wordbox rm bailout
  export     导出                     --format json|csv  -o 文件
  import     导入                     wordbox import data.json
  skill      安装 AI skill            wordbox skill install [--scope workspace|global|ask] [--dir 目录] [--bin 路径] [--db 路径]
             卸载 / 查看路径           wordbox skill uninstall [--scope ...]   |   wordbox skill path [--scope ...]
  db         打印数据库路径
  version    版本

通用: --db 指定数据库（默认 ~/.wordbox/wordbox.db，或环境变量 WORDBOX_DB）
`

func main() {
	args := os.Args[1:]
	cmd := "serve"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		cmd, args = args[0], args[1:]
	}
	switch cmd {
	case "serve", "run", "web":
		serveCmd(args)
	case "add":
		addCmd(args)
	case "due", "today":
		dueCmd(args)
	case "stats":
		statsCmd(args)
	case "list", "ls":
		listCmd(args)
	case "prefs", "pref":
		prefsCmd(args)
	case "master", "mastered":
		masterCmd(args)
	case "example", "examples":
		exampleCmd(args)
	case "rm", "delete", "del":
		rmCmd(args)
	case "export":
		exportCmd(args)
	case "import":
		importCmd(args)
	case "skill":
		skillCmd(args)
	case "db":
		fs := newFS("db")
		db := fs.String("db", store.DefaultDBPath(), "数据库路径")
		parseAny(fs, args)
		fmt.Println(*db)
	case "version", "-v", "--version", "-version":
		fmt.Println("wordbox", version)
	case "help", "-h", "--help", "-help":
		fmt.Printf(usage, version)
	default:
		fmt.Fprintf(os.Stderr, "未知命令 %q\n\n%s", cmd, fmt.Sprintf(usage, version))
		os.Exit(2)
	}
}

func newFS(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	return fs
}

// parseAny 解析 flag，但允许 flag 写在位置参数之后（wordbox example rm "end up" --n 1）。
func parseAny(fs *flag.FlagSet, args []string) {
	var flags, pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if len(a) > 1 && a[0] == '-' {
			name := strings.TrimLeft(a, "-")
			if strings.Contains(name, "=") {
				flags = append(flags, a)
				continue
			}
			if f := fs.Lookup(name); f != nil {
				if b, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && b.IsBoolFlag() {
					flags = append(flags, a)
					continue
				}
			}
			if i+1 < len(args) {
				flags = append(flags, a, args[i+1])
				i++
			} else {
				flags = append(flags, a)
			}
			continue
		}
		pos = append(pos, a)
	}
	_ = fs.Parse(append(append(flags, "--"), pos...))
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "错误:", err)
	os.Exit(1)
}

func openStore(db string) *store.Store {
	st, err := store.Open(db)
	if err != nil {
		fatal(err)
	}
	return st
}

func openBrowser(url string) {
	var c *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		c = exec.Command("open", url)
	case "windows":
		c = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		c = exec.Command("xdg-open", url)
	}
	_ = c.Start()
}

func serveCmd(args []string) {
	fs := newFS("serve")
	addr := fs.String("addr", os.Getenv("WORDBOX_ADDR"), "监听地址 host:port（可与 --host / --port 组合，后者优先）")
	host := fs.String("host", "", "监听主机（默认取 WORDBOX_HOST，否则 127.0.0.1）")
	port := fs.Int("port", -1, "端口（默认取 WORDBOX_PORT，否则 7610）；0 = 随机空闲端口")
	db := fs.String("db", store.DefaultDBPath(), "数据库路径")
	noOpen := fs.Bool("no-open", os.Getenv("WORDBOX_NO_OPEN") != "", "不自动打开浏览器")
	parseAny(fs, args)

	listenHost, listenPort := resolveListen(*addr, *host, *port)
	ln, err := net.Listen("tcp", net.JoinHostPort(listenHost, listenPort))
	if err != nil {
		fatal(fmt.Errorf("监听 %s:%s 失败: %w\n提示：端口可能被占用，用 --port 指定其他端口，或 --port 0 随机选一个空闲端口", listenHost, listenPort, err))
	}
	actualPort := portOf(ln.Addr().String())
	displayHost := listenHost
	if displayHost == "" || displayHost == "0.0.0.0" || displayHost == "::" {
		displayHost = "127.0.0.1"
	}
	url := "http://" + net.JoinHostPort(displayHost, actualPort)

	st := openStore(*db)
	dist, err := web.Dist()
	if err != nil {
		fatal(err)
	}
	srv := &http.Server{Handler: api.New(st, dist), ReadHeaderTimeout: 10 * time.Second}
	fmt.Printf("wordbox %s\n  数据库  %s\n  地址    %s\n  Ctrl+C 退出\n", version, st.Path, url)
	if !*noOpen {
		openBrowser(url)
	}
	if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
		fatal(err)
	}
}

// resolveListen 决定监听的主机和端口：显式参数 > --addr > 环境变量 > 默认值。
func resolveListen(addr, host string, port int) (listenHost, listenPort string) {
	listenHost, listenPort = envOr("WORDBOX_HOST", "127.0.0.1"), strconv.Itoa(envInt("WORDBOX_PORT", 7610))
	if addr != "" {
		h, p, err := net.SplitHostPort(addr)
		if err != nil {
			fatal(fmt.Errorf("--addr 需要 host:port 形式，如 127.0.0.1:7610"))
		}
		listenHost, listenPort = h, p
	}
	if host != "" {
		listenHost = host
	}
	if port >= 0 {
		listenPort = strconv.Itoa(port)
	}
	return listenHost, listenPort
}

func portOf(addr string) string {
	_, p, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	return p
}

func envInt(k string, def int) int {
	if v := os.Getenv(k); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 && n <= 65535 {
			return n
		}
	}
	return def
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func addCmd(args []string) {
	fs := newFS("add")
	db := fs.String("db", store.DefaultDBPath(), "数据库路径")
	asJSON := fs.Bool("json", false, "以 JSON 输出结果")
	strict := fs.Bool("strict", false, "表达在原句中找不到时直接拒绝（默认只警告）；item 里的 force 或 --force 可放行")
	force := fs.Bool("force", false, "有把握时跳过\"表达取自原句\"校验，全部直接写入")
	noCheck := fs.Bool("no-check", false, "跳过校验且不提示")
	parseAny(fs, args)

	var data []byte
	var err error
	if fs.NArg() > 0 && fs.Arg(0) != "-" {
		data, err = os.ReadFile(fs.Arg(0))
	} else {
		data, err = io.ReadAll(os.Stdin)
	}
	if err != nil {
		fatal(err)
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		fatal(fmt.Errorf("没有输入 JSON（通过 stdin 或文件传入）"))
	}
	var p store.Payload
	if err := json.Unmarshal(data, &p); err != nil {
		fatal(fmt.Errorf("JSON 解析失败: %w", err))
	}
	total := 0
	for _, pk := range p.Sentences {
		total += len(pk.Items)
	}
	if total == 0 {
		if *asJSON {
			fmt.Println(`{"sentence_id":0,"added":[],"merged":[],"entries":[]}`)
		} else {
			fmt.Println("📚 没有需要记录的表达")
		}
		return
	}
	// 校验：每个表达都要能在它所在的那句话里找到。
	// 给了 match 按 match 找；force / --force 的条目不校验。
	var warnings, forced []string
	for _, pk := range p.Sentences {
		for _, in := range pk.Items {
			if strings.TrimSpace(pk.Text) == "" {
				continue
			}
			if in.Force || *force || *noCheck {
				if !*noCheck {
					forced = append(forced, in.Expression)
				}
				continue
			}
			needle := in.Expression
			if in.Match != "" {
				needle = in.Match
			}
			if miss := store.NotExtracted(pk.Text, needle); len(miss) > 0 {
				w := fmt.Sprintf("%s  ←  %s", needle, pk.Text)
				if in.Match != "" {
					w = fmt.Sprintf("%s（match=%q 也不在句中）  ←  %s", in.Expression, in.Match, pk.Text)
				}
				warnings = append(warnings, w)
			}
		}
	}
	if len(warnings) > 0 {
		head := "⚠ 以下表达在原句里找不到——items 必须取自所在的 sentence.text："
		if *strict {
			fmt.Fprintln(os.Stderr, head)
			for _, w := range warnings {
				fmt.Fprintf(os.Stderr, "  ✗ %s\n", w)
			}
			fmt.Fprintln(os.Stderr, "  确实来自这句（不规则变形等）→ 给该条目加 \"match\": \"句中形式\" 后重试；有把握也可 \"force\": true")
			os.Exit(1)
		}
		if !*asJSON {
			fmt.Println(head)
			for _, w := range warnings {
				fmt.Printf("  ✗ %s\n", w)
			}
			fmt.Println("  （取错了就改正后重新 add；确实来自这句只是变形，可加 \"match\" 或 \"force\": true）")
		}
	}
	if len(forced) > 0 && !*asJSON {
		fmt.Printf("⚡ 未校验直接写入（force）：%s\n", strings.Join(forced, " · "))
	}
	st := openStore(*db)
	settings, err := st.GetSettings()
	if err != nil {
		fatal(err)
	}
	res, err := st.AddPayload(p, settings.Sched)
	if err != nil {
		fatal(err)
	}
	res.Warnings = warnings
	res.Forced = forced
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(res)
		return
	}
	fmt.Printf("📚 已收录 %d 条（新增 %d，合并 %d）→ %s\n", len(res.Entries), len(res.Added), len(res.Merged), st.Path)
	for _, e := range res.Entries {
		mark := "+"
		if e.Action == "merged" {
			mark = "~"
		}
		typeName := map[string]string{"word": "单词", "phrase": "搭配", "pattern": "句式"}[e.Type]
		meaning := e.Meaning
		if r := []rune(meaning); len(r) > 40 {
			meaning = string(r[:40]) + "…"
		}
		fmt.Printf("  %s %-4s %-36s %s\n", mark, typeName, e.Expression, meaning)
	}
	if len(res.Merged) > 0 {
		fmt.Println("  （~ 表示词库中已存在，已补充例句 / 释义）")
	}
}

// rmCmd 删除词条：wordbox rm <表达>...
func rmCmd(args []string) {
	fs := newFS("rm")
	db := fs.String("db", store.DefaultDBPath(), "数据库路径")
	lang := fs.String("lang", "en", "语言")
	parseAny(fs, args)
	if fs.NArg() == 0 {
		fatal(fmt.Errorf("请提供要删除的表达，多个用空格分隔"))
	}
	st := openStore(*db)
	for _, expr := range fs.Args() {
		it, err := st.GetItemByExpression(*lang, expr)
		if err != nil {
			fmt.Printf("  ? %s（词库中没有）\n", expr)
			continue
		}
		if err := st.DeleteItem(it.ID); err != nil {
			fatal(err)
		}
		fmt.Printf("  🗑 已删除 #%d %s\n", it.ID, it.Expression)
	}
}

// exampleCmd 管理某词条的例句：wordbox example list <表达> | wordbox example rm <表达> --n 2 | --all
func exampleCmd(args []string) {
	if len(args) == 0 {
		fatal(fmt.Errorf("用法: wordbox example list <表达>  |  wordbox example rm <表达> --n 序号 | --all"))
	}
	sub, args := args[0], args[1:]
	fs := newFS("example " + sub)
	db := fs.String("db", store.DefaultDBPath(), "数据库路径")
	lang := fs.String("lang", "en", "语言")
	n := fs.Int("n", 0, "要删除的例句序号（从 1 起，按 list 顺序）")
	all := fs.Bool("all", false, "删除全部例句")
	parseAny(fs, args)
	if fs.NArg() == 0 {
		fatal(fmt.Errorf("请提供表达"))
	}
	st := openStore(*db)
	for _, expr := range fs.Args() {
		it, err := st.GetItemByExpression(*lang, expr)
		if err != nil {
			fmt.Printf("  ? %s（词库中没有）\n", expr)
			continue
		}
		switch sub {
		case "list", "ls":
			fmt.Printf("%s（%d 条例句）\n", it.Expression, len(it.Examples))
			for i, ex := range it.Examples {
				fmt.Printf("  %d. %s\n", i+1, ex.Text)
				if ex.Translation != "" {
					fmt.Printf("     %s\n", ex.Translation)
				}
			}
		case "rm", "remove", "delete", "del":
			switch {
			case *all:
				for _, ex := range append([]store.Example(nil), it.Examples...) {
					if _, err := st.DeleteExampleByID(ex.ID); err != nil {
						fatal(err)
					}
				}
				fmt.Printf("  🗑 %s 已删除全部 %d 条例句\n", it.Expression, len(it.Examples))
			case *n >= 1 && *n <= len(it.Examples):
				ex := it.Examples[*n-1]
				if _, err := st.DeleteExampleByID(ex.ID); err != nil {
					fatal(err)
				}
				fmt.Printf("  🗑 %s 已删除例句: %s\n", it.Expression, ex.Text)
			default:
				fmt.Printf("  ? %s 有 %d 条例句，请用 --n 指定序号：\n", it.Expression, len(it.Examples))
				for i, ex := range it.Examples {
					fmt.Printf("      %d. %s\n", i+1, ex.Text)
				}
				os.Exit(2)
			}
		default:
			fatal(fmt.Errorf("未知子命令 %q", sub))
		}
	}
}

func dueCmd(args []string) {
	fs := newFS("due")
	db := fs.String("db", store.DefaultDBPath(), "数据库路径")
	parseAny(fs, args)
	st := openStore(*db)
	settings, err := st.GetSettings()
	if err != nil {
		fatal(err)
	}
	d, err := st.Dashboard(settings, st.Today())
	if err != nil {
		fatal(err)
	}
	sess, _ := st.Session(settings, d.Today)
	fmt.Printf("📅 %s\n  今日队列  复习 %d + 新词 %d\n  每日新词上限 %d（还有 %d 个未学）\n", d.Today, sess.Reviews, sess.New, d.NewToday, d.New)
	if d.DailyTotal > 0 {
		fmt.Printf("  今日额度  %d / %d（复习 + 新学，还剩 %d）\n", d.DailyTotal-d.LeftToday, d.DailyTotal, d.LeftToday)
	}
	fmt.Printf("  今日已复习 %d · 正确率 %.0f%%\n  连续打卡  %d 天 · 学习中 %d · 已掌握 %d\n",
		d.DoneToday, d.Retention7*100, d.Streak, d.Learning, d.Mastered)
	if d.Queue > 0 {
		fmt.Println("  打开 wordbox 开始学习 → wordbox serve")
	}
}

func statsCmd(args []string) {
	fs := newFS("stats")
	db := fs.String("db", store.DefaultDBPath(), "数据库路径")
	parseAny(fs, args)
	st := openStore(*db)
	settings, _ := st.GetSettings()
	out, err := st.Stats(settings, st.Today())
	if err != nil {
		fatal(err)
	}
	d := out.Dashboard
	fmt.Printf("词库 %d（单词 %d · 搭配 %d · 句式 %d）\n未学习 %d · 学习中 %d（成熟 %d / 年轻 %d）· 已掌握 %d\n复习总次数 %d · 近 30 天正确率 %.0f%% · 连续打卡 %d 天\n",
		d.Total, out.ByType["word"], out.ByType["phrase"], out.ByType["pattern"],
		d.New, d.Learning, out.Mature, out.Young, d.Mastered, out.TotalReviews, out.Retention30*100, d.Streak)
}

func listCmd(args []string) {
	fs := newFS("list")
	db := fs.String("db", store.DefaultDBPath(), "数据库路径")
	q := fs.String("q", "", "关键词")
	typ := fs.String("type", "all", "word|phrase|pattern|all")
	status := fs.String("status", "all", "new|learning|mastered|all")
	sortBy := fs.String("sort", "created", "created|updated|due|expression|ease|interval")
	limit := fs.Int("limit", 100, "数量")
	parseAny(fs, args)
	st := openStore(*db)
	items, total, err := st.ListItems(store.ItemFilter{Q: *q, Type: *typ, Status: *status, Sort: *sortBy, Limit: *limit})
	if err != nil {
		fatal(err)
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "ID\t类型\t表达\t释义\t状态\t间隔\t下次复习")
	for _, it := range items {
		meaning := []rune(it.Meaning)
		if len(meaning) > 30 {
			meaning = meaning[:30]
		}
		due := it.Due
		if it.Status == sched.StatusMastered {
			due = "—"
		}
		fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\t%d 天\t%s\n", it.ID,
			map[string]string{"word": "单词", "phrase": "搭配", "pattern": "句式"}[it.Type], it.Expression, string(meaning),
			map[sched.Status]string{sched.StatusNew: "未学", sched.StatusLearning: "学习中", sched.StatusMastered: "已掌握"}[it.Status], it.Interval, due)
	}
	w.Flush()
	fmt.Printf("共 %d 条\n", total)
}

func printPrefs(p store.Preferences) {
	focus := make([]string, len(p.Focus))
	for i, f := range p.Focus {
		focus[i] = map[string]string{"word": "单词", "phrase": "搭配", "pattern": "句式"}[f]
		if focus[i] == "" {
			focus[i] = f
		}
	}
	yesno := map[bool]string{true: "是", false: "否"}[p.AutoRecord]
	updated := p.UpdatedAt
	if updated == "" {
		updated = "尚未修改过，全部为默认值"
	}
	fmt.Printf("🎯 记录偏好（%s）\n", updated)
	fmt.Printf("  自动记录  %s\n", yesno)
	fmt.Printf("  难度门槛  %s\n", p.Difficulty)
	fmt.Printf("  学习目标  %s\n", orDash(p.Goal))
	fmt.Printf("  每句上限  %d\n", p.MaxPerSentence)
	fmt.Printf("  重点      %s\n", strings.Join(focus, " > "))
	fmt.Printf("  话题      %s\n", orDash(strings.Join(p.Topics, ", ")))
	fmt.Printf("  不记录    %s\n", orDash(strings.Join(p.Avoid, ", ")))
	fmt.Printf("  已引导    %s\n", yesnoOf(p.Onboarded))
	if len(p.Notes) > 0 {
		fmt.Println("  备注：")
		for _, n := range p.Notes {
			fmt.Printf("   - [%s] %s\n", n.At, n.Text)
		}
	}
}

func orDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "（未设置）"
	}
	return s
}

func yesnoOf(b bool) string {
	if b {
		return "是"
	}
	return "否"
}

// listFlag 可重复出现的字符串参数，每次追加一个值。
type listFlag []string

func (l *listFlag) String() string { return strings.Join(*l, ",") }
func (l *listFlag) Set(v string) error {
	v = strings.TrimSpace(v)
	if v != "" {
		*l = append(*l, v)
	}
	return nil
}

// prefPatch 只携带要修改的字段；指针为 nil 表示不改，切片为 nil 表示不改（空切片表示清空）。
type prefPatch struct {
	Onboarded      *bool            `json:"onboarded"`
	AutoRecord     *bool            `json:"auto_record"`
	Difficulty     *string          `json:"difficulty"`
	Goal           *string          `json:"goal"`
	MaxPerSentence *int             `json:"max_per_sentence"`
	Focus          []string         `json:"focus"`
	Topics         []string         `json:"topics"`
	Avoid          []string         `json:"avoid"`
	Languages      []string         `json:"languages"`
	Notes          []store.PrefNote `json:"notes"`
}

func prefsCmd(args []string) {
	sub := "show"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub, args = args[0], args[1:]
	}
	switch sub {
	case "show", "get":
		fs := newFS("prefs")
		db := fs.String("db", store.DefaultDBPath(), "数据库路径")
		asJSON := fs.Bool("json", false, "以 JSON 输出")
		parseAny(fs, args)
		st := openStore(*db)
		p, err := st.GetPreferences()
		if err != nil {
			fatal(err)
		}
		if *asJSON {
			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			_ = enc.Encode(p)
			return
		}
		printPrefs(p)
	case "set":
		prefsSet(args)
	case "note":
		fs := newFS("prefs note")
		db := fs.String("db", store.DefaultDBPath(), "数据库路径")
		parseAny(fs, args)
		text := strings.Join(fs.Args(), " ")
		if strings.TrimSpace(text) == "" {
			fatal(fmt.Errorf("请提供备注内容"))
		}
		st := openStore(*db)
		p, err := st.AddPrefNote(text)
		if err != nil {
			fatal(err)
		}
		fmt.Printf("已记录备注：%s\n", text)
		_ = p
	default:
		fatal(fmt.Errorf("未知 prefs 子命令 %q（可用：show / set / note）", sub))
	}
}

func prefsSet(args []string) {
	fs := newFS("prefs set")
	db := fs.String("db", store.DefaultDBPath(), "数据库路径")
	quiet := fs.Bool("q", false, "只输出结果，不重新打印偏好")
	auto := fs.String("auto", "", "true|false，翻译后是否自动记录")
	difficulty := fs.String("difficulty", "", "难度门槛，如 \"考研\"")
	goal := fs.String("goal", "", "学习目标，如 \"雅思 7 分\"")
	maxN := fs.Int("max", -1, "每句最多记录条数")
	focus := fs.String("focus", "", "重点类型，覆盖，如 phrase,pattern,word")
	var addFocus listFlag
	fs.Var(&addFocus, "add-focus", "追加重点类型，可重复")
	topics := fs.String("topics", "", "感兴趣的话题，覆盖，逗号分隔")
	var addTopic, removeTopic listFlag
	fs.Var(&addTopic, "add-topic", "追加话题，可重复")
	fs.Var(&removeTopic, "remove-topic", "移除话题，可重复")
	avoid := fs.String("avoid", "", "不记录的类别/话题，覆盖，逗号分隔")
	var addAvoid listFlag
	fs.Var(&addAvoid, "add-avoid", "追加不记录的类别，可重复")
	note := fs.String("note", "", "追加一条备注（用户原话或概括）")
	onboarded := fs.Bool("onboarded", false, "标记已引导过用户")
	asJSON := fs.String("json", "", "用 JSON 补丁更新，如 '{\"difficulty\":\"考研\"}'")
	parseAny(fs, args)

	st := openStore(*db)
	p, err := st.GetPreferences()
	if err != nil {
		fatal(err)
	}
	changed := []string{}
	setBool := func(name string, dst *bool, v string) {
		if v == "" {
			return
		}
		b, err := strconv.ParseBool(v)
		if err != nil {
			fatal(fmt.Errorf("--%s 需要 true 或 false", name))
		}
		*dst = b
		changed = append(changed, name)
	}
	setString := func(name string, dst *string, v string) {
		if v == "" {
			return
		}
		*dst = strings.TrimSpace(v)
		changed = append(changed, name)
	}
	if *asJSON != "" {
		var patch prefPatch
		if err := json.Unmarshal([]byte(*asJSON), &patch); err != nil {
			fatal(fmt.Errorf("JSON 解析失败: %w", err))
		}
		applyPrefPatch(&p, &patch, &changed)
	}
	setBool("auto", &p.AutoRecord, *auto)
	setString("difficulty", &p.Difficulty, *difficulty)
	setString("goal", &p.Goal, *goal)
	if *maxN >= 0 {
		p.MaxPerSentence = *maxN
		changed = append(changed, "max")
	}
	if *focus != "" {
		p.Focus = strings.Split(*focus, ",")
		changed = append(changed, "focus")
	}
	if len(addFocus) > 0 {
		p.Focus = append(p.Focus, addFocus...)
		changed = append(changed, "focus")
	}
	if *topics != "" {
		p.Topics = strings.Split(*topics, ",")
		changed = append(changed, "topics")
	}
	if len(addTopic) > 0 {
		p.Topics = append(p.Topics, addTopic...)
		changed = append(changed, "topics")
	}
	if len(removeTopic) > 0 {
		var kept []string
		for _, t := range p.Topics {
			drop := false
			for _, r := range removeTopic {
				if strings.EqualFold(t, strings.TrimSpace(r)) {
					drop = true
				}
			}
			if !drop {
				kept = append(kept, t)
			}
		}
		p.Topics = kept
		changed = append(changed, "topics")
	}
	if *avoid != "" {
		p.Avoid = strings.Split(*avoid, ",")
		changed = append(changed, "avoid")
	}
	if len(addAvoid) > 0 {
		p.Avoid = append(p.Avoid, addAvoid...)
		changed = append(changed, "avoid")
	}
	if *note != "" {
		p.Notes = append(p.Notes, store.PrefNote{At: st.Now().Format("2006-01-02 15:04"), Text: strings.TrimSpace(*note)})
		changed = append(changed, "note")
	}
	if *onboarded {
		p.Onboarded = true
		changed = append(changed, "onboarded")
	}
	saved, err := st.SavePreferences(p)
	if err != nil {
		fatal(err)
	}
	seen := map[string]bool{}
	uniq := changed[:0]
	for _, c := range changed {
		if !seen[c] {
			seen[c] = true
			uniq = append(uniq, c)
		}
	}
	changed = uniq
	if len(changed) == 0 {
		fmt.Println("没有要修改的字段。可用：--auto --difficulty --goal --max --focus --add-focus --topics --add-topic --remove-topic --avoid --add-avoid --note --onboarded --json")
		return
	}
	fmt.Printf("✅ 已更新偏好：%s\n", strings.Join(changed, ", "))
	if !*quiet {
		fmt.Println()
		printPrefs(saved)
	}
}

func applyPrefPatch(p *store.Preferences, patch *prefPatch, changed *[]string) {
	if patch.Onboarded != nil {
		p.Onboarded = *patch.Onboarded
		*changed = append(*changed, "onboarded")
	}
	if patch.AutoRecord != nil {
		p.AutoRecord = *patch.AutoRecord
		*changed = append(*changed, "auto")
	}
	if patch.Difficulty != nil {
		p.Difficulty = *patch.Difficulty
		*changed = append(*changed, "difficulty")
	}
	if patch.Goal != nil {
		p.Goal = *patch.Goal
		*changed = append(*changed, "goal")
	}
	if patch.MaxPerSentence != nil {
		p.MaxPerSentence = *patch.MaxPerSentence
		*changed = append(*changed, "max")
	}
	if patch.Focus != nil {
		p.Focus = patch.Focus
		*changed = append(*changed, "focus")
	}
	if patch.Topics != nil {
		p.Topics = patch.Topics
		*changed = append(*changed, "topics")
	}
	if patch.Avoid != nil {
		p.Avoid = patch.Avoid
		*changed = append(*changed, "avoid")
	}
	if patch.Languages != nil {
		p.Languages = patch.Languages
		*changed = append(*changed, "languages")
	}
	if patch.Notes != nil {
		p.Notes = patch.Notes
		*changed = append(*changed, "notes")
	}
}

func masterCmd(args []string) {
	fs := newFS("master")
	db := fs.String("db", store.DefaultDBPath(), "数据库路径")
	lang := fs.String("lang", "en", "语言")
	undo := fs.Bool("undo", false, "撤销：恢复为学习中")
	parseAny(fs, args)
	if fs.NArg() == 0 {
		fatal(fmt.Errorf("请提供要标记的表达，多个用空格分隔"))
	}
	st := openStore(*db)
	for _, expr := range fs.Args() {
		if *undo {
			it, err := st.GetItemByExpression(*lang, expr)
			if err != nil {
				fmt.Printf("  ? %s（词库中没有）\n", expr)
				continue
			}
			it, err = st.SetStatus(it.ID, sched.StatusLearning)
			if err != nil {
				fatal(err)
			}
			fmt.Printf("  ↩ %s 已恢复为学习中\n", it.Expression)
			continue
		}
		action, _, err := st.MarkMastered(*lang, expr)
		if err != nil {
			fatal(err)
		}
		switch action {
		case "added":
			fmt.Printf("  ★ %s 已标记为已掌握（新建）\n", expr)
		case "updated":
			fmt.Printf("  ★ %s 已标记为已掌握\n", expr)
		default:
			fmt.Printf("  = %s 本来就是已掌握\n", expr)
		}
	}
}

func exportCmd(args []string) {
	fs := newFS("export")
	db := fs.String("db", store.DefaultDBPath(), "数据库路径")
	format := fs.String("format", "json", "json|csv")
	out := fs.String("o", "", "输出文件（默认 stdout）")
	parseAny(fs, args)
	st := openStore(*db)
	var w io.Writer = os.Stdout
	if *out != "" {
		f, err := os.Create(*out)
		if err != nil {
			fatal(err)
		}
		defer f.Close()
		w = f
	}
	switch *format {
	case "csv":
		if err := st.WriteCSV(w); err != nil {
			fatal(err)
		}
	default:
		ex, err := st.Export()
		if err != nil {
			fatal(err)
		}
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		if err := enc.Encode(ex); err != nil {
			fatal(err)
		}
	}
	if *out != "" {
		fmt.Printf("已导出到 %s\n", *out)
	}
}

func importCmd(args []string) {
	fs := newFS("import")
	db := fs.String("db", store.DefaultDBPath(), "数据库路径")
	parseAny(fs, args)
	if fs.NArg() == 0 {
		fatal(fmt.Errorf("请指定要导入的 JSON 文件"))
	}
	st := openStore(*db)
	settings, _ := st.GetSettings()
	for _, name := range fs.Args() {
		data, err := os.ReadFile(name)
		if err != nil {
			fatal(err)
		}
		var ex store.Export
		if err := json.Unmarshal(data, &ex); err == nil && ex.Version > 0 {
			added, merged, err := st.Import(&ex, settings.Sched)
			if err != nil {
				fatal(err)
			}
			fmt.Printf("导入 %s：新增 %d，已存在 %d\n", name, added, merged)
			continue
		}
		var p store.Payload
		if err := json.Unmarshal(data, &p); err != nil {
			fatal(fmt.Errorf("%s: %w", name, err))
		}
		res, err := st.AddPayload(p, settings.Sched)
		if err != nil {
			fatal(err)
		}
		fmt.Printf("导入 %s：新增 %d，已存在 %d\n", name, len(res.Added), len(res.Merged))
	}
}

func skillCmd(args []string) {
	sub := "install"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub, args = args[0], args[1:]
	}
	switch sub {
	case "install":
		skillInstall(args)
	case "uninstall", "remove", "rm":
		skillUninstall(args)
	case "path", "where":
		skillPath(args)
	case "show":
		data, err := fs.ReadFile(wordbox.SkillFS, "skills/wordbox/SKILL.md")
		if err != nil {
			fatal(err)
		}
		fmt.Print(string(data))
	default:
		fatal(fmt.Errorf("未知 skill 子命令 %q（可用：install / uninstall / path / show）", sub))
	}
}

// scope 安装范围：工作区（./.agents/skills）或全局（~/.agents/skills）。
type scope string

const (
	scopeAsk       scope = "ask"
	scopeWorkspace scope = "workspace"
	scopeGlobal    scope = "global"
)

func parseScope(v string) (scope, error) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "ask":
		return scopeAsk, nil
	case "workspace", "work", "project", "local", "w":
		return scopeWorkspace, nil
	case "global", "user", "g":
		return scopeGlobal, nil
	}
	return "", fmt.Errorf("未知的 scope %q（可选 workspace / global / ask）", v)
}

func workspaceSkillDir() string {
	cwd, err := os.Getwd()
	if err != nil || cwd == "" {
		cwd = "."
	}
	return filepath.Join(cwd, ".agents", "skills", "wordbox")
}

func globalSkillDir() string {
	if v := os.Getenv("WORDBOX_SKILL_DIR"); v != "" {
		return v
	}
	home, _ := os.UserHomeDir()
	if home == "" {
		home = "."
	}
	return filepath.Join(home, ".agents", "skills", "wordbox")
}

func scopeDir(sc scope) string {
	if sc == scopeGlobal {
		return globalSkillDir()
	}
	return workspaceSkillDir()
}

func scopeName(sc scope) string {
	if sc == scopeGlobal {
		return "全局"
	}
	return "工作区"
}

func isTerminal(f *os.File) bool {
	fi, err := f.Stat()
	return err == nil && (fi.Mode()&os.ModeCharDevice) != 0
}

// promptScope 在终端里询问安装范围；非交互环境默认工作区。
func promptScope() (scope, error) {
	if !isTerminal(os.Stdin) {
		fmt.Fprintln(os.Stderr, "（非交互环境：默认安装到工作区，用 --scope global 指定全局）")
		return scopeWorkspace, nil
	}
	fmt.Println("安装 AI skill 到哪里？")
	fmt.Printf("  [1] 工作区  %s\n", workspaceSkillDir())
	fmt.Printf("  [2] 全局    %s\n", globalSkillDir())
	fmt.Print("请选择（回车 = 工作区，q 取消）：")
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && strings.TrimSpace(line) == "" {
		// 读不到输入（stdin 是 NUL / 已关闭）：按默认工作区处理，不报错
		fmt.Fprintln(os.Stderr, "（读不到输入：默认安装到工作区，用 --scope global 指定全局）")
		return scopeWorkspace, nil
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "", "1", "w", "workspace":
		return scopeWorkspace, nil
	case "2", "g", "global":
		return scopeGlobal, nil
	case "q", "quit", "n", "no":
		return "", fmt.Errorf("已取消")
	}
	return "", fmt.Errorf("无效选择 %q", strings.TrimSpace(line))
}

func resolveTarget(sc scope, dir string) (target string, name string, err error) {
	if dir != "" {
		return dir, "指定目录", nil
	}
	if sc == scopeAsk {
		if sc, err = promptScope(); err != nil {
			return "", "", err
		}
	}
	return scopeDir(sc), scopeName(sc), nil
}

func exePath() string {
	p, err := os.Executable()
	if err != nil {
		p = "wordbox"
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	return filepath.ToSlash(p)
}

func skillPath(args []string) {
	flags := newFS("skill path")
	sc := flags.String("scope", "workspace", "workspace|global")
	db := flags.String("db", store.DefaultDBPath(), "数据库路径（仅用于显示）")
	flags.Parse(args)
	s, err := parseScope(*sc)
	if err != nil {
		fatal(err)
	}
	if s == scopeAsk {
		s = scopeWorkspace
	}
	fmt.Println(scopeDir(s))
	_ = db
}

func isWordboxSkill(dir string) bool {
	data, err := os.ReadFile(filepath.Join(dir, "SKILL.md"))
	return err == nil && strings.Contains(string(data), "name: wordbox")
}

func skillUninstall(args []string) {
	flags := newFS("skill uninstall")
	sc := flags.String("scope", "workspace", "workspace|global")
	dir := flags.String("dir", "", "直接指定目录")
	force := flags.Bool("force", false, "目录内容不是 wordbox skill 时也删除")
	flags.Parse(args)
	s, err := parseScope(*sc)
	if err != nil {
		fatal(err)
	}
	target, name, err := resolveTarget(s, *dir)
	if err != nil {
		fatal(err)
	}
	if _, err := os.Stat(target); errors.Is(err, fs.ErrNotExist) {
		fmt.Printf("%s 未安装 skill：%s\n", name, target)
		return
	}
	if !isWordboxSkill(target) && !*force {
		fatal(fmt.Errorf("%s 不是 wordbox skill 目录，已拒绝删除（确认后可加 --force）", target))
	}
	if err := os.RemoveAll(target); err != nil {
		fatal(err)
	}
	// 顺手清掉空的父目录
	for d := filepath.Dir(target); d != "." && d != string(filepath.Separator); d = filepath.Dir(d) {
		if entries, err := os.ReadDir(d); err != nil || len(entries) > 0 {
			break
		}
		if err := os.Remove(d); err != nil {
			break
		}
	}
	fmt.Printf("🗑 已从%s卸载 skill：%s\n", name, target)
	if other := scopeDir(map[scope]scope{scopeWorkspace: scopeGlobal, scopeGlobal: scopeWorkspace}[s]); s != scopeAsk && other != target && isWordboxSkill(other) {
		fmt.Printf("   （另一处仍有一份：%s）\n", other)
	}
}

func skillInstall(args []string) {
	flags := newFS("skill install")
	sc := flags.String("scope", "ask", "workspace|global|ask（默认 ask：终端里询问，非交互默认工作区）")
	dir := flags.String("dir", "", "直接指定安装目录（优先于 --scope）")
	bin := flags.String("bin", exePath(), "wordbox 可执行文件路径")
	db := flags.String("db", store.DefaultDBPath(), "数据库路径")
	force := flags.Bool("force", false, "覆盖已存在的文件")
	flags.Parse(args)

	s, err := parseScope(*sc)
	if err != nil {
		fatal(err)
	}
	target, name, err := resolveTarget(s, *dir)
	if err != nil {
		fatal(err)
	}

	const root = "skills/wordbox"
	installed := []string{}
	err = fs.WalkDir(wordbox.SkillFS, root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := wordbox.SkillFS.ReadFile(p)
		if err != nil {
			return err
		}
		rel := strings.TrimPrefix(p, root+"/")
		dest := filepath.Join(target, filepath.FromSlash(rel))
		if _, err := os.Stat(dest); err == nil && !*force {
			if rel != "SKILL.md" {
				return nil
			}
			// SKILL.md 可能被用户改过，只在仍含占位符时覆盖
			if old, _ := os.ReadFile(dest); !strings.Contains(string(old), "{{BIN}}") {
				return nil
			}
		}
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return err
		}
		rendered := strings.NewReplacer("{{BIN}}", filepath.ToSlash(*bin), "{{DB}}", filepath.ToSlash(*db)).Replace(string(data))
		if err := os.WriteFile(dest, []byte(rendered), 0o644); err != nil {
			return err
		}
		installed = append(installed, rel)
		return nil
	})
	if err != nil {
		fatal(err)
	}
	fmt.Printf("✅ skill 已安装到%s\n   %s\n", name, target)
	for _, f := range installed {
		fmt.Println("   ·", f)
	}
	if len(installed) == 0 {
		fmt.Println("   （文件已是最新，未改动；用 --force 覆盖）")
	}
	other := map[scope]scope{scopeWorkspace: scopeGlobal, scopeGlobal: scopeWorkspace}[s]
	if other != "" && other != scopeAsk && isWordboxSkill(scopeDir(other)) {
		fmt.Printf("   ⚠ 另一处也有一份（%s）；同名 skill 发生冲突时 pi 只加载先发现的那个，建议只保留一处\n", scopeDir(other))
	}
	fmt.Printf("   CLI: %s\n   DB:  %s\n   在 pi 中执行 /reload，然后用 /skill:wordbox 触发。\n", filepath.ToSlash(*bin), filepath.ToSlash(*db))
}
