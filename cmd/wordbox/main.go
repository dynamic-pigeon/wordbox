// Command wordbox 是一个词汇库 + 遗忘曲线复习服务：部署在服务器上，单用户，带认证。
//
//	wordbox serve            启动服务（默认命令）：Web UI + JSON API + MCP，默认 0.0.0.0:7610
//	wordbox token [--rotate] 查看 / 轮换 API token（给 AI / MCP 用）
//	wordbox mcp              stdio MCP 代理：把 MCP 工具调用转成对 wordbox 服务的 API 请求
//	wordbox skill ...        安装 / 卸载 AI skill
//	wordbox version
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"wordbox"
	"wordbox/internal/api"
	"wordbox/internal/auth"
	"wordbox/internal/client"
	"wordbox/internal/config"
	mcpserver "wordbox/internal/mcp"
	"wordbox/internal/store"
	"wordbox/internal/web"
)

var version = "0.2.0"

const usage = `wordbox %s — 词汇库 + 遗忘曲线复习服务（单用户，带认证）

用法: wordbox <命令> [参数]

  serve      启动服务                  --addr host:port  --host 0.0.0.0  --port 7610  --data ./data  --no-open
             环境变量：WORDBOX_PASSWORD（必须）、WORDBOX_USERNAME（默认 admin）、WORDBOX_TOKEN、WORDBOX_DATA、WORDBOX_HOST/PORT/ADDR
  token      查看给 AI / MCP 用的 token  wordbox token [--rotate] [--data 目录]
  mcp        stdio MCP 代理             环境变量 WORDBOX_URL、WORDBOX_TOKEN
  skill      安装 AI skill              wordbox skill install [--scope workspace|global|ask] [--url 地址] [--token 令牌] [--data 目录]
             卸载 / 查看路径             wordbox skill uninstall [--scope ...]  |  wordbox skill path [--scope ...]
  version    版本

数据全部在数据目录里（默认 ./data）：wordbox.db 是 SQLite 词库，config.json 存 API token。
`

func main() {
	args := os.Args[1:]
	cmd := "serve"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		cmd, args = args[0], args[1:]
	}
	switch cmd {
	case "serve", "run":
		serveCmd(args)
	case "token":
		tokenCmd(args)
	case "mcp":
		mcpCmd(args)
	case "skill":
		skillCmd(args)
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

// parseAny 解析 flag，但允许 flag 写在位置参数之后。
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

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// ---------------------------------------------------------------------------
// serve
// ---------------------------------------------------------------------------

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

func isLoopback(host string) bool {
	return host == "127.0.0.1" || host == "localhost" || host == "::1"
}

func serveCmd(args []string) {
	fs := newFS("serve")
	addr := fs.String("addr", os.Getenv("WORDBOX_ADDR"), "监听地址 host:port（可与 --host / --port 组合，后者优先）")
	host := fs.String("host", "", "监听主机（默认取 WORDBOX_HOST，否则 0.0.0.0）")
	port := fs.Int("port", -1, "端口（默认取 WORDBOX_PORT，否则 7610）；0 = 随机空闲端口")
	data := fs.String("data", "", "数据目录（默认取 WORDBOX_DATA，否则 ./data）")
	noOpen := fs.Bool("no-open", os.Getenv("WORDBOX_NO_OPEN") != "", "不自动打开浏览器")
	parseAny(fs, args)

	dir := config.Dir(*data)
	password := os.Getenv("WORDBOX_PASSWORD")
	if strings.TrimSpace(password) == "" {
		fatal(fmt.Errorf("请先设置密码再启动：WORDBOX_PASSWORD=你的密码 wordbox serve（用户名默认 admin，可用 WORDBOX_USERNAME 改）"))
	}
	username := envOr("WORDBOX_USERNAME", "admin")
	token, err := config.EnsureToken(dir)
	if err != nil {
		fatal(fmt.Errorf("读取 / 生成 token 失败: %w", err))
	}
	a, err := auth.New(auth.Options{Username: username, Password: password, Token: token})
	if err != nil {
		fatal(err)
	}
	st, err := store.Open(config.DBPath(dir))
	if err != nil {
		fatal(err)
	}
	dist, err := web.Dist()
	if err != nil {
		fatal(err)
	}
	srv := api.New(st, a, dist, version)
	mcpSrv := mcpserver.NewServer(srv, version)
	srv.SetMCP(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return mcpSrv }, &mcp.StreamableHTTPOptions{SessionTimeout: time.Hour}))

	listenHost, listenPort := resolveListen(*addr, *host, *port)
	ln, err := net.Listen("tcp", net.JoinHostPort(listenHost, listenPort))
	if err != nil {
		fatal(fmt.Errorf("监听 %s:%s 失败: %w\n提示：端口可能被占用，用 --port 指定其他端口", listenHost, listenPort, err))
	}
	actualPort := portOf(ln.Addr().String())
	displayHost := listenHost
	if displayHost == "" || displayHost == "0.0.0.0" || displayHost == "::" {
		displayHost = "127.0.0.1"
	}
	url := "http://" + net.JoinHostPort(displayHost, actualPort)

	fmt.Printf("wordbox %s\n  用户    %s\n  数据    %s\n  地址    %s%s\n  MCP     %s/mcp\n  Token   wordbox token 查看（AI 用它调 API / MCP）\n  Ctrl+C 退出\n",
		version, username, dir, url,
		map[bool]string{true: "", false: "（监听 " + listenHost + "，所有网卡均可访问）"}[isLoopback(listenHost)], url)
	if !*noOpen && isLoopback(listenHost) {
		openBrowser(url)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	config.WatchToken(ctx, dir, 2*time.Second, func(t string) {
		a.SetToken(t)
		fmt.Printf("  API token 已轮换（wordbox token --rotate），旧 token 失效\n")
	})
	httpServer := &http.Server{Handler: srv, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpServer.Shutdown(shutdownCtx)
	}()
	if err := httpServer.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		fatal(err)
	}
	_ = st.Close()
}

// resolveListen 决定监听的主机和端口：显式参数 > --addr > 环境变量 > 默认值。
func resolveListen(addr, host string, port int) (listenHost, listenPort string) {
	listenHost, listenPort = envOr("WORDBOX_HOST", "0.0.0.0"), strconv.Itoa(envInt("WORDBOX_PORT", 7610))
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

// ---------------------------------------------------------------------------
// token
// ---------------------------------------------------------------------------

func tokenCmd(args []string) {
	fs := newFS("token")
	data := fs.String("data", "", "数据目录（默认取 WORDBOX_DATA，否则 ./data）")
	rotate := fs.Bool("rotate", false, "生成新 token 并写入 config.json（旧 token 立即失效）")
	parseAny(fs, args)
	dir := config.Dir(*data)
	if config.TokenFromEnv() {
		if *rotate {
			fatal(fmt.Errorf("token 由环境变量 WORDBOX_TOKEN 指定，请直接修改它"))
		}
		fmt.Println(strings.TrimSpace(os.Getenv("WORDBOX_TOKEN")))
		return
	}
	var t string
	var err error
	if *rotate {
		t, err = config.Rotate(dir)
		if err == nil {
			fmt.Fprintln(os.Stderr, "已轮换：旧 token 立即失效；运行中的 wordbox 会在几秒内加载新 token")
		}
	} else {
		t, err = config.EnsureToken(dir)
	}
	if err != nil {
		fatal(err)
	}
	fmt.Println(t)
}

// ---------------------------------------------------------------------------
// mcp（stdio 代理）
// ---------------------------------------------------------------------------

func mcpCmd(args []string) {
	fs := newFS("mcp")
	url := fs.String("url", os.Getenv("WORDBOX_URL"), "wordbox 服务地址（默认取 WORDBOX_URL）")
	token := fs.String("token", os.Getenv("WORDBOX_TOKEN"), "API token（默认取 WORDBOX_TOKEN）")
	parseAny(fs, args)
	if strings.TrimSpace(*url) == "" || strings.TrimSpace(*token) == "" {
		fatal(fmt.Errorf("需要环境变量 WORDBOX_URL（如 https://wordbox.example.com）和 WORDBOX_TOKEN（wordbox token 查看）"))
	}
	c := client.New(*url, *token)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	// 服务暂时连不上不算致命：客户端连上 stdio 之后，工具调用会报出具体错误
	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := c.Ping(pingCtx); err != nil {
		fmt.Fprintln(os.Stderr, "wordbox mcp: 连不上服务 —", err)
	}
	if err := mcpserver.ServeStdio(ctx, c, version); err != nil && ctx.Err() == nil {
		fatal(err)
	}
}

// ---------------------------------------------------------------------------
// skill
// ---------------------------------------------------------------------------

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
	flags.Parse(args)
	s, err := parseScope(*sc)
	if err != nil {
		fatal(err)
	}
	if s == scopeAsk {
		s = scopeWorkspace
	}
	fmt.Println(scopeDir(s))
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
	for d := filepath.Dir(target); d != "." && d != string(filepath.Separator); d = filepath.Dir(d) {
		if entries, err := os.ReadDir(d); err != nil || len(entries) > 0 {
			break
		}
		if err := os.Remove(d); err != nil {
			break
		}
	}
	fmt.Printf("🗑 已从%s卸载 skill：%s\n", name, target)
}

func skillInstall(args []string) {
	flags := newFS("skill install")
	sc := flags.String("scope", "ask", "workspace|global|ask（默认 ask：终端里询问，非交互默认工作区）")
	dir := flags.String("dir", "", "直接指定安装目录（优先于 --scope）")
	url := flags.String("url", os.Getenv("WORDBOX_URL"), "wordbox 服务地址（默认取 WORDBOX_URL，否则 http://127.0.0.1:7610）")
	token := flags.String("token", "", "API token（默认取 WORDBOX_TOKEN，其次本地数据目录里的 config.json）")
	data := flags.String("data", "", "本地数据目录（--token 未给时从这里读 config.json；默认取 WORDBOX_DATA，否则 ./data）")
	force := flags.Bool("force", false, "覆盖已存在的文件")
	flags.Parse(args)

	base := strings.TrimRight(strings.TrimSpace(*url), "/")
	if base == "" {
		base = "http://127.0.0.1:7610"
	}
	tok := strings.TrimSpace(*token)
	if tok == "" {
		tok = strings.TrimSpace(os.Getenv("WORDBOX_TOKEN"))
	}
	if tok == "" {
		var err error
		if tok, err = config.Token(config.Dir(*data)); err != nil {
			fatal(err)
		}
		if tok == "" {
			fatal(fmt.Errorf("没有可用的 token：先启动一次 wordbox（会在数据目录生成 config.json），或用 --token 指定"))
		}
	}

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
		rendered := strings.NewReplacer("{{URL}}", base, "{{TOKEN}}", tok).Replace(string(data))
		if old, err := os.ReadFile(dest); err == nil && !*force && string(old) == rendered {
			return nil // 内容一样就不动
		}
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dest, []byte(rendered), 0o600); err != nil {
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
	if other := map[scope]scope{scopeWorkspace: scopeGlobal, scopeGlobal: scopeWorkspace}[s]; other != "" && isWordboxSkill(scopeDir(other)) {
		fmt.Printf("   ⚠ 另一处也有一份（%s）；同名 skill 发生冲突时 pi 只加载先发现的那个，建议只保留一处\n", scopeDir(other))
	}
	fmt.Printf("   Server %s\n   Token  %s…（已写入 SKILL.md，不要提交到仓库）\n", base, tok[:min(8, len(tok))])
	fmt.Printf("   在 pi 中执行 /reload；之后翻译句子时 AI 会自动调用 API。\n")
	fmt.Printf("   MCP（可选，二选一）：\n     pi mcp add -l wordbox --url %s/mcp --bearer-token-env-var WORDBOX_TOKEN\n     或 stdio 代理：%s mcp（需设置 WORDBOX_URL=%s 与 WORDBOX_TOKEN）\n", base, exePath(), base)
}
