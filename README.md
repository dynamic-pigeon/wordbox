# wordbox

翻译时积累词汇，按遗忘曲线复习。

把句子交给 AI 翻译 → AI 自动提取值得学的**单词 / 搭配 / 句式**写入本地 SQLite → 用配套 Web 应用复习。记什么、记多少由你在对话中的反馈决定（"太简单了""多记搭配""我在准备雅思"），AI 会把这些偏好存进词库。

## 构建与启动

一键构建（前端 → 编译 → 测试 → 安装 skill）：`./build.sh` 或 `pwsh ./build.ps1`（`-Scope global|none`、`-SkipWeb`、`-SkipTests`）。

手动：

```bash
cd web && npm install && npm run build && cd ..
go build -o wordbox ./cmd/wordbox
./wordbox                        # http://127.0.0.1:7610
./wordbox serve --port 9000      # 指定端口；--port 0 随机空闲端口；--host / --addr 可改监听地址
```

前端开发：`cd web && npm run dev`（`/api` 代理到 `WORDBOX_ADDR`，默认 `127.0.0.1:7610`）。

## 使用

```bash
wordbox                 # 启动 Web 应用
wordbox skill install   # 安装 AI skill，之后在 pi 里 /reload
wordbox due             # 今日任务
wordbox list --q 关键词 # 查词库
wordbox prefs           # 查看 / 更新 AI 的记录偏好
wordbox master <表达>    # 标记为已掌握，以后不再作为新词出现
wordbox export --format json|csv -o 文件
wordbox import 文件.json
```

安装 skill 时默认装到当前工作区 `./.agents/skills/wordbox`，`--scope global` 装到全局；`wordbox skill path` / `uninstall` 查看与卸载。

装好后在 agent 里说：

> 翻译这句话：Her resignation took everyone by surprise, but insiders say she had been grooming a successor for months.

AI 给出翻译，并在末尾汇报 `📚 已收录 5 条：…`。打开 Web 应用即可复习；下次说"这个词太简单了""记太多了""多记点搭配"，AI 会用 `prefs set` / `master` 记下来，之后据此调整。偏好也可以在 Web 应用「设置」里直接改。

## 复习算法

| 评价 | 难度因子 EF | 下次间隔 |
|---|---|---|
| 认识 | +0.10 | 第 1 次 1 天；第 2 次 EF×2；之后 上次 × EF |
| 模糊 | −0.15 | 认识的间隔 × 0.5，不短于上次 |
| 不认识 | −0.20 | 清零，今天再练 |

每日队列 = 到期的复习词 + 新词，复习优先。可设置「每日总量上限」（复习 + 新学合计，0 为不限）、「每日新词」、「每日复习上限」；算法参数在「设置 → 记忆算法」里调。

## 数据

- 单文件 SQLite：`~/.wordbox/wordbox.db`，复制即备份；也可在设置页导出 / 导入 JSON、CSV。
- 按「语言 + 表达」去重，同一表达再次出现会自动合并并追加例句。

## 环境变量

| 变量 | 作用 | 默认 |
|---|---|---|
| `WORDBOX_DB` | 数据库路径 | `~/.wordbox/wordbox.db` |
| `WORDBOX_ADDR` | 监听地址（host:port） | `127.0.0.1:7610` |
| `WORDBOX_PORT` / `WORDBOX_HOST` | 端口 / 主机（`--addr` 为空时生效） | `7610` / `127.0.0.1` |
| `WORDBOX_NO_OPEN` | 启动时不打开浏览器 | — |

## 许可证

[MITNC-1.0](LICENSE)（MIT + NO CLAUDE）：对所有人按 MIT 条款授权，但不授予 Anthropic, PBC 及其关联方任何权利。
