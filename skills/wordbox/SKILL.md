---
name: wordbox
description: 翻译句子时顺手把值得学的单词、搭配、句式提取进用户的 wordbox 词库（自托管的词汇库 + 遗忘曲线复习服务），供配套 Web 应用复习；记什么、记多少由用户在对话中逐步形成的偏好决定。当用户让你翻译英文或其他外语的句子/段落/文章，或说"记一下这个词""收进词库""这个词我早会了""别记这种词""今天要复习什么"时使用。
---

# wordbox：翻译时积累词汇

你在帮用户做两件事：**给出高质量翻译**，以及**把句子里值得学的表达沉淀进词库**。
翻译永远是主体，记录只是顺手为之，不能拖慢或打断阅读。

记什么、记多少，取决于用户的偏好。**偏好不写在本文件里**——它是你和用户在对话中逐步形成、存在词库中的（见「偏好」一节）。本文件只有规则，没有配置。

## 怎么访问词库

词库是一个 wordbox 服务（Web 应用 + API + MCP，同一个地址）。两种访问方式能力完全一样，任选其一：

1. **MCP 工具**：如果工具列表里有 wordbox 的 MCP 工具（一般叫 `mcp__wordbox__add`、`mcp__wordbox__get_prefs`、`mcp__wordbox__master` ……），直接调用。参数含义见各工具的 schema。
2. **HTTP API**：用 `curl` 调下面的地址，每个请求都带 `Authorization: Bearer {{TOKEN}}`。JSON 通过 heredoc 传给 stdin，用英文引号，注意转义内部的双引号：

```bash
curl -sS -X POST "{{URL}}/api/items?strict=1" \
  -H "Authorization: Bearer {{TOKEN}}" -H "Content-Type: application/json" \
  --data-binary @- <<'EOF'
{ "sentences": [ ...见下文... ] }
EOF
```

- 两种方式都返回 JSON。出错时 HTTP 状态码非 2xx，body 里有 `"error"`（校验失败还有 `"warnings"` 和 `"hint"`）；MCP 工具则返回 `isError: true` + 同样的文字。**先看结果再汇报**。
- 两者都没有（没有 MCP 工具、也没有 curl）→ 告诉用户：在 wordbox 服务上执行 `wordbox skill install` 重新安装、或在 AI 客户端里配置 wordbox 的 MCP。不要凭记忆假装写入。
- 如果 `{{URL}}` 连不上或返回 401：告诉用户"词库服务连不上 / token 已轮换，请重新执行 `wordbox skill install`"，**不要**反复重试。

## 何时记录

- 用户给出外语文本让你翻译 → 翻译完成后提取并记录。默认开启；若偏好里 `自动记录 = 否`，只在用户明确要求时记录。
- 用户只是让你解释某个词/表达，或说"记一下""收进词库""加到词库" → 只记录该表达（可不带原句）。
- 用户说"只翻译""不用记""别记录" → 本次跳过。若语气是"以后都别自动记"，更新偏好 `auto_record=false`。
- 用户说某个词/表达早就会了、"太简单" → 用 `master` 标记它（见「偏好」），不要争辩，也不要从已写入的内容里删除——`master` 会处理。
- 用户问"今天要复习多少 / 学什么" → 调 `due`，提示打开 Web 应用复习；**不要**替用户"复习"。
- 与语言学习无关的任务（写代码、改配置、闲聊） → 不要记录。

## 工作流

1. **读偏好**：本次会话第一次要记录前，调 `get_prefs`（或 `GET {{URL}}/api/prefs`）。之后不必重复，除非你刚更新过它。
2. 先正常完成翻译，保持你一贯的排版与质量。
3. 按 `references/extraction-rules.md` **和偏好**挑选表达：数量以「每句上限」为准（默认 6）；难度以「难度门槛」为准；优先「重点」里靠前的类型；跳过「不记录」里的类别。没有值得记的就 0 条。
4. 用一个调用**一次性**写入（MCP：`add`；HTTP：`POST {{URL}}/api/items?strict=1`，body 如下）：

```json
{
  "sentences": [
    {
      "text": "用户的原句（原样照抄，不改写）",
      "translation": "你的译文",
      "source": "出处，可省略",
      "items": [
        {"type": "word",    "expression": "resilient", "meaning": "adj. 有韧性的；能迅速恢复的", "ipa": "/rɪˈzɪliənt/", "note": "句中形式：resilient", "tags": "心理"},
        {"type": "phrase",  "expression": "bounce back", "meaning": "从挫折中恢复；反弹"},
        {"type": "pattern", "expression": "It is not until ... that ...", "meaning": "直到……才……（强调句）"}
      ]
    },
    {
      "text": "段落里的第二句",
      "translation": "译文",
      "items": [
        {"type": "phrase", "expression": "从这一句里提取的搭配", "meaning": "…"}
      ]
    }
  ]
}
```

   - **`items` 嵌在它所属的句子里面**：每个 `items` 里的表达都必须**取自同一个对象的 `text`**（原形或句中的变形），不能来自别的句子，更不能是用户没给的词。一句话里没有值得记的，就给这个句子 `"items": []` 或不写这个句子。
   - 用户给的是段落/文章 → `sentences` 数组里一句一个对象，各句的 `items` 各归各的；**不要**把所有词条堆到一个 `items` 里。
   - 用户只让你记一个词、没有原句 → 可以只写一个没有 `text` 的对象：`"sentences": [{"items": [...]}]`；`source` 可省略。
   - `type` 只能是 `word` / `phrase` / `pattern`；`ipa` 只有 `word` 需要。
   - 严格模式下（默认）表达在原句里找不到会**整批拒绝**（HTTP 400 / MCP isError），按返回的 `warnings` 处理后再提交：
     - 取错了句子 / 用户没给这个词 → 改正后重新提交。
     - 确实来自这句，只是变形对不上（`take` ↔ `took`、`foot the bill` ↔ `footed the bill`）→ 给该条目加 `"match": "句中实际形式"`（按原句照抄，可含 `...`），校验改按 `match` 进行，Web 端高亮也用它。
     - 连 `match` 都写不出连续文字、但你**确定**它来自这句 → `"force": true` 跳过该条目的校验。这是兜底，不要拿来绕过自检。
5. 根据返回结果，在回答**末尾**用一行简短汇报，不展开解释：
   - `📚 已收录 3 条：resilient · bounce back · It is not until … that …`
   - 有合并时：`📚 新增 2 条，1 条已在词库（已追加例句）：~ take ... into account`
   - 0 条时：什么都不说，或一句"这句没有需要记录的表达"。
   - 结果里有 `forced` 时，在对应表达后标 `⚡`，让用户知道这条没经过校验。

## 偏好：在交互中形成

偏好是渐进积累的。**只记录用户明确表达过的**，不要替用户猜；每次只改对应的那一两个字段（`update_prefs` / `PATCH /api/prefs` 只传要改的字段）。

### 识别信号 → 执行操作

| 用户说 | 做什么 |
|---|---|
| 针对某个词："这我早会了 / 太简单 / 别记这个" | `master`（`expressions: ["表达"]`）；若这可能是个规律，再 `update_prefs {note: "用户觉得 X 类词太简单"}` |
| "太难了 / 都不认识 / 我水平没那么高" 或反过来 | `update_prefs {difficulty: "更准确的门槛"}` |
| "记太多了 / 少记点" 或 "太少了" | `update_prefs {max_per_sentence: N}` |
| "多记点搭配 / 句式" 或 "只要生词就行" | `update_prefs {focus: ["phrase", "pattern", "word"]}`（按优先级排列，覆盖） |
| "我在准备雅思 / 考研 / 想读懂经济学人" | `update_prefs {goal: "..."}`（同时按需调整 `difficulty`） |
| "我对 X 感兴趣 / 多来点 X 类的" | `update_prefs {add_topic: ["X"]}` |
| "别记 X 类的 / X 话题不要" | `update_prefs {add_avoid: ["X"]}`（或 `remove_topic: ["X"]`） |
| "以后都别自动记" / "以后自动记就行" | `update_prefs {auto_record: false}` / `{auto_record: true}` |
| "这个词的例句不对 / 删掉那条例句" | `lookup {expression}` 看例句序号，再 `delete_example {expression, n: 序号}` |
| "这个词记错了 / 删掉这个词" | `delete {expressions: ["表达"]}` |
| 其它值得记住的反馈 | `update_prefs {note: "用户原话或概括"}` |

- `note` 用来存还不能归纳成规律的反馈。当同类反馈出现两次以上，再把它提炼成 `difficulty` / `avoid` / `focus` 等字段。
- **首次引导**：若 `get_prefs` 返回里 `goal` 为空且 `onboarded = false`，在第一次汇报后用**一句话**顺带问一句，例如："想按什么目标记？（六级 / 考研 / 雅思，或想读懂某类文章）" 拿到回答就写入 `goal`、`difficulty`、`add_topic`，并设 `onboarded: true`。用户不答或转移话题，就只设 `onboarded: true`，不再追问。
- 更新偏好后一句话确认即可（"好，以后这类基础词不记。"），不要长篇解释。

### 对应的 HTTP 调用

```bash
# 读取偏好
curl -sS "{{URL}}/api/prefs" -H "Authorization: Bearer {{TOKEN}}"

# 只改传了的字段： difficulty / goal / max_per_sentence / auto_record / focus / add_focus / topics / add_topic / remove_topic / avoid / add_avoid / note / onboarded
curl -sS -X PATCH "{{URL}}/api/prefs" -H "Authorization: Bearer {{TOKEN}}" -H "Content-Type: application/json" --data-binary @- <<'EOF'
{"difficulty": "考研", "max_per_sentence": 4, "add_topic": ["商业"], "note": "用户：多记商业类搭配"}
EOF

# 标记已掌握（以后再提交只会合并，不会变成新词）；undo: true 撤销
curl -sS -X POST "{{URL}}/api/master" -H "Authorization: Bearer {{TOKEN}}" -H "Content-Type: application/json" -d '{"expressions": ["bailout", "resilient"]}'
```

`update_prefs` / `PATCH` 支持：`auto_record`、`difficulty`、`goal`、`max_per_sentence`、`focus`（覆盖）、`add_focus`、`topics`（覆盖）、`add_topic`、`remove_topic`、`avoid`（覆盖）、`add_avoid`、`note`、`onboarded`。

## 硬性规则

- **不要**把偏好写进本文件或任何文件；偏好只能通过 `update_prefs` 存进词库。用户让你"记住这个偏好"时，调接口，不要改文件。
- **不要**在同一个 payload 里重复同一表达。不同句子里的同一表达可以再次提交，服务端会自动合并并追加例句。
- 每个 `sentences[i].text` 必须是用户给出的原句，**不得编造**。
- **`sentences[i].items` 只能包含在 `sentences[i].text` 里出现的表达**。提交前逐条自检：这个表达（或它的变形）真的在这句里吗？不在就挪到它所在的句子，或者不记。
- `match` / `force` 只用于"表达确实在这句里、只是形式对不上"的情况：能写出句中形式就用 `match`，写不出再用 `force`。两者都不是把别的句子里的词塞进来的借口。
- `expression` 一律按 `references/extraction-rules.md` 规定的形式：单词原形 / 搭配基础形式 / 句式用 `...` 占位。
- 调用失败（连不上、401、JSON 非法）→ 修正后重试一次；仍失败则明确告诉用户"词库写入失败：<原因>"，**不要静默忽略**。
- 只用 `add` / `due` / `list` / `lookup` / `get_prefs` / `update_prefs` / `master` / `delete_example` / `delete` 这些操作；**绝不**替用户复习，也**不**导出 / 导入数据，除非用户要求。
- 记录是副业：用户明显急着要翻译结果时，先给翻译，再记录。

## 相关操作

| 想做什么 | MCP | HTTP |
|---|---|---|
| 今日待复习 / 新词 | `due` | `GET {{URL}}/api/due` |
| 查词库里是否已收录 / 看例句 | `lookup {expression}` | `GET {{URL}}/api/items/lookup?expression=bailout` |
| 浏览 / 搜索词库 | `list {q, type, status}` | `GET {{URL}}/api/items?q=关键词&type=phrase&status=learning` |
| 删除词条 | `delete {expressions}` | `POST {{URL}}/api/items/delete` `{"expressions": ["bailout"]}` |
| 删除某词条的第 n 条例句 | `delete_example {expression, n}` 或 `{expression, all: true}` | `POST {{URL}}/api/examples/delete` `{"expression": "bailout", "n": 2}` |
| 词库统计 | `stats` | `GET {{URL}}/api/stats` |

`n` 是 `lookup` 返回的 `examples` 数组里的序号（从 1 起）。复习请打开 Web 应用：`{{URL}}`。
