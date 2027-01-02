# wordbox

翻译时积累词汇，按遗忘曲线复习。

把句子交给 AI 翻译 → AI 通过 **API / MCP** 自动提取值得学的**单词 / 搭配 / 句式**写进词库 → 用配套 Web 应用复习。记什么、记多少由你在对话中的反馈决定（"太简单了""多记搭配""我在准备雅思"），AI 会把这些偏好存进词库。

单个二进制、单用户、带认证，可以直接部署在服务器上；所有数据都在一个目录里。

## 构建与启动

一键构建（前端 → 编译 → 测试 → 安装 skill）：`./build.sh` 或 `pwsh ./build.ps1`（`-Scope global|none`、`-SkipWeb`、`-SkipTests`）。

手动：

```bash
cd web && npm install && npm run build && cd ..
go build -o wordbox ./cmd/wordbox

WORDBOX_PASSWORD=你的密码 ./wordbox            # http://127.0.0.1:7610，数据在 ./data
WORDBOX_PASSWORD=你的密码 ./wordbox --port 9000 # 指定端口；--host / --addr 可改监听地址；--data 改数据目录
```

前端开发：`cd web && npm run dev`（`/api` 代理到 `WORDBOX_ADDR`，默认 `127.0.0.1:7610`）。

## 认证

没有用户系统，只有一组账号：

| 谁 | 怎么认证 |
|---|---|
| 浏览器（Web 应用） | 用户名 + 密码登录，拿一个 HttpOnly Cookie 会话（30 天滑动过期）。账号来自环境变量 `WORDBOX_USERNAME`（默认 `admin`）/ `WORDBOX_PASSWORD`（**必须设置**）。 |
| AI / 程序（API、MCP） | 长期 Bearer token：`wordbox token` 查看，`wordbox token --rotate` 轮换（运行中的服务几秒内生效，旧 token 立即失效）。也可用 `WORDBOX_TOKEN` 直接指定。 |

`/api/*`（除 `health`、`login`）和 `/mcp` 都要认证；前端静态文件公开。登录失败按 IP 限速。

## 让 AI 用上词库

AI 侧有两种等价的方式，skill 会优先用 MCP，没有就退回 curl 调 API：

**1. 安装 skill**（教 AI 何时记、记什么、怎么调）

```bash
./wordbox skill install                       # 默认装到 ./.agents/skills/wordbox，token 自动从 ./data/config.json 读取
./wordbox skill install --scope global        # 装到 ~/.agents/skills
./wordbox skill install --url https://wordbox.example.com --token <token>   # 服务在远端时
```

装好后在 pi 里 `/reload`。然后对 agent 说：

> 翻译这句话：Her resignation took everyone by surprise, but insiders say she had been grooming a successor for months.

AI 给出翻译，并在末尾汇报 `📚 已收录 5 条：…`。下次说"这个词太简单了""记太多了""多记点搭配"，AI 会更新偏好 / 标记已掌握，之后据此调整。偏好也可以在 Web 应用「设置」里直接改。

**2. 配置 MCP**（可选，让 AI 以原生工具的方式访问）

服务自带 streamable HTTP 端点 `https://<host>/mcp`（只接受 Bearer token）。pi 里：

```bash
export WORDBOX_TOKEN=$(./wordbox token)
pi mcp add -l wordbox --url http://127.0.0.1:7610/mcp --bearer-token-env-var WORDBOX_TOKEN
```

其他客户端在 `mcp.json` 里写：

```json
{ "mcpServers": { "wordbox": {
    "url": "http://127.0.0.1:7610/mcp",
    "headers": { "Authorization": "Bearer ${WORDBOX_TOKEN}" } } } }
```

或者用 stdio 代理（适合客户端不方便带 header 的情况）：

```json
{ "mcpServers": { "wordbox": {
    "command": "/path/to/wordbox", "args": ["mcp"],
    "env": { "WORDBOX_URL": "http://127.0.0.1:7610", "WORDBOX_TOKEN": "..." } } } }
```

工具：`add`、`due`、`list`、`lookup`、`get_prefs`、`update_prefs`、`master`、`delete`、`delete_example`、`stats`。刻意没有"复习"——AI 不能替用户复习。

## API 速览

所有请求带 `Authorization: Bearer <token>`，请求和响应都是 JSON。

| 方法 | 路径 | 说明 |
|---|---|---|
| `POST` | `/api/login` | `{username, password}` → 设置 Cookie |
| `POST` | `/api/items?strict=1` | 写入：`{"sentences":[{"text": 原句, "translation": 译文, "items":[{"type","expression","meaning","match?","force?"}]}]}`。严格模式下有表达不在原句里就整批拒绝（400 + `warnings`） |
| `GET` | `/api/due` `/api/stats` `/api/dashboard` | 今日任务 / 统计 |
| `GET` | `/api/items?q=&type=&status=` | 浏览词库 |
| `GET` | `/api/items/lookup?expression=` | 按表达精确查词条（含例句） |
| `POST` | `/api/master` | `{"expressions":[...], "undo": false}` 标记 / 撤销已掌握 |
| `POST` | `/api/items/delete` | `{"expressions":[...]}` 删除词条 |
| `POST` | `/api/examples/delete` | `{"expression", "n" \| "all"}` 删除例句 |
| `GET` / `PUT` / `PATCH` | `/api/prefs` | 读 / 整份覆盖 / 只改传了的字段（`difficulty`、`max_per_sentence`、`add_topic`、`note` ……） |
| `GET` | `/api/export?format=json\|csv` · `POST` `/api/import` | 备份 / 恢复 |

```bash
TOKEN=$(./wordbox token)
curl -sS -X POST "http://127.0.0.1:7610/api/items?strict=1" \
  -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" --data-binary @- <<'EOF'
{"sentences":[{"text":"Her resignation took everyone by surprise.","translation":"她的辞职让所有人措手不及。",
  "items":[{"type":"phrase","expression":"take sb by surprise","meaning":"使某人措手不及","match":"took everyone by surprise"}]}]}
EOF
```

## 部署到服务器

**Docker**（`docker-compose.yml` 已备好）：

```bash
WORDBOX_PASSWORD=你的密码 docker compose up -d --build   # http://服务器:7610，数据在命名卷 wordbox-data 里
docker compose exec wordbox wordbox token                 # 查看 token
```

**裸二进制**：把 `wordbox` 放到服务器，设 `WORDBOX_PASSWORD`，用 systemd / supervisor 跑 `wordbox serve --data /var/lib/wordbox`。默认监听 `0.0.0.0:7610`；建议前面放 nginx / caddy 做 HTTPS（服务会识别 `X-Forwarded-Proto: https` 给 Cookie 加 Secure）。升级 = 替换二进制重启；没有数据库迁移。

## 复习算法

| 评价 | 难度因子 EF | 下次间隔 |
|---|---|---|
| 认识 | +0.10 | 第 1 次 1 天；第 2 次 EF×2；之后 上次 × EF |
| 模糊 | −0.15 | 认识的间隔 × 0.5，不短于上次 |
| 不认识 | −0.20 | 清零，今天再练 |

每日队列 = 到期的复习词 + 新词，复习优先。可设置「每日总量上限」（复习 + 新学合计，0 为不限）、「每日新词」、「每日复习上限」；算法参数在「设置 → 记忆算法」里调。

## 数据

全部在数据目录里（默认 `./data`，`--data` / `WORDBOX_DATA` 可改），复制整个目录即备份：

- `wordbox.db` — 单文件 SQLite 词库（按「语言 + 表达」去重，同一表达再次出现会自动合并并追加例句）
- `config.json` — API token

也可以在设置页导出 / 导入 JSON、CSV。

## 环境变量

| 变量 | 作用 | 默认 |
|---|---|---|
| `WORDBOX_PASSWORD` | 登录密码（**必须**） | — |
| `WORDBOX_USERNAME` | 登录用户名 | `admin` |
| `WORDBOX_TOKEN` | API token；不设则自动生成到 `data/config.json` | — |
| `WORDBOX_DATA` | 数据目录 | `./data` |
| `WORDBOX_ADDR` | 监听地址（host:port） | `0.0.0.0:7610` |
| `WORDBOX_PORT` / `WORDBOX_HOST` | 端口 / 主机（`--addr` 为空时生效） | `7610` / `0.0.0.0` |
| `WORDBOX_NO_OPEN` | 本地启动时不自动打开浏览器 | — |
| `WORDBOX_URL` / `WORDBOX_TOKEN` | `wordbox mcp`（stdio 代理）与 `skill install` 用 | — |

## 许可证

[MITNC-1.0](LICENSE)（MIT + NO CLAUDE）：对所有人按 MIT 条款授权，但不授予 Anthropic, PBC 及其关联方任何权利。
