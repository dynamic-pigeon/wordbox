# 提取规则

## 1. 判断是否值得记录

目标：用户在通过阅读 / 翻译学外语（默认英语），希望下次能**认出并主动运用**这些表达。记录的标准是：

> 用户下次看到可能不认识，或者认识但**不会用**的表达。

- 难度门槛以偏好（`get_prefs`）里的「难度门槛」为准（初始为 **B2 及以上**：CET-6 / 考研 / 雅思 6.5+）。门槛为 B2 时跳过 CET-4 以下的基础词（take、important、provide ……）。
- 每句数量以偏好里的「每句上限」为准（初始 6）。**宁缺毋滥**：没有值得记的就写 0 条，不要为了凑数硬凑。
- 偏好里的「重点」决定优先级（初始：搭配 > 句式 > 单词），「不记录」里的类别一律跳过，「话题」里的内容可以适当多挑。
- 优先级：**地道搭配 / 句式 > 生词**。用户往往认识每个词却写不出这个句子，这类表达最有价值。
- 同一个 payload 内不要重复；同一表达在不同句子里再次出现时可以再次提交（服务端会合并并追加例句），但基础词不要反复提交。

## 1.5 词条必须取自它所在的那句话

写入时 `items` 嵌在 `sentences[i]` 里面，**每个表达都必须能在这一句的 `text` 里找到**（原形或句中的变形）。这是硬约束，服务端会校验：严格模式下（默认）整批拒绝并在 `warnings` 里列出是哪条、为什么。

- 用户给一段话 → 一句一个对象，各句的 `items` 各归各的。第 2 句里的搭配不能写进第 1 句的 `items`。
- 不要把整段里所有词条堆进一个 `items`，也不要为了"凑数"从译文或自己的联想里挑词。
- 没有原句、用户只让记一个词 → 该对象不写 `text`，只放 `items`。
- 表达在句中以变形出现（`ended up` ↔ `end up`、`was` ↔ `be`）是允许的，按下面「表达形式」写基础形式。

示例（两句话，各提各的）：

```json
{"sentences": [
  {"text": "He ended up paying the bill.", "translation": "他最后付了账。", "items": [
    {"type": "phrase", "expression": "end up", "meaning": "最终（做某事）"},
    {"type": "word",   "expression": "bill", "meaning": "n. 账单"}]},
  {"text": "She's as stubborn as a mule.", "translation": "她倔得像头骡子。", "items": [
    {"type": "pattern", "expression": "as ... as", "meaning": "像……一样……"}]}
]}
```

反例：把 `foot the bill` 写进第 1 句的 `items`（句里根本没有）→ 返回 `warnings: ["foot the bill  ←  He ended up paying the bill."]`，整批未写入，应改正后重新提交。

## 2. 三种类型

| type | 含义 | 例 |
|---|---|---|
| `word` | 单个词（含派生词、合成词） | resilient, scrutiny, underway |
| `phrase` | 搭配、短语动词、习语、固定名词短语 | bounce back, a double-edged sword, take ... into account |
| `pattern` | 可复用的句式 / 语法结构，用 `...` 或 sb/sth 占位 | It is not until ... that ..., Had it not been for ..., The more ..., the more ... |

判断口诀：**能整体搬家用的是 pattern，能整体搬家但不能拆的是 phrase，剩下的是 word**。

## 3. 字段要求

### expression
- `word`：记录**原形**（lemma）。句中若是变形（took → take，resilient 不变），在 `note` 开头写 `句中形式：took`。
- `phrase`：记录基础形式，可变部分用 `sb` / `sth` / `...` 占位：`take ... into account`、`keep sb at arm's length`。
- `pattern`：用 `...` 占位，保持真实语序，首字母大写：`It is not until ... that ...`、`There is more to ... than meets the eye`。
- 不要带句末标点，不要用中文引号包裹。

### meaning
- 简洁中文释义，以词性开头：`v. 从挫折中恢复；反弹` / `n. 审视，仔细检查`。
- 多义词**只给句中用到的 1~2 个义项**，不要词典式罗列。
- `pattern` 写成 `句型：直到……才……`，并补一个短语说明语气或结构（强调句 / 倒装 / 虚拟语气）。

### ipa
- 仅 `word` 需要，美式 IPA，形如 `/rɪˈzɪliənt/`。不确定就不填，**不要编造**。

### note
- 用法要点：常见搭配、语域（正式 / 口语 / 中性）、易混词辨析、句中形式。可空。
- 一两句话即可，不要写成百科。

### match
- 表达在这句里的**实际形式**，按原句照抄：`take ... into account` → `"match": "took ... into account"`；`foot the bill` → `"match": "footed the bill"`。
- 校验器按 `match` 在句中查找，所以不规则变形不再被拒；Web 端高亮也用它。
- 只在表达本身在句中找不到时才需要；`end up` 对 `ended up` 这类规则变形校验器自己能对上，不用写。

### force
- `true` 时跳过这条的"取自原句"校验。**仅当表达确定来自这句、而 `match` 写不出连续文字**（被插入的词隔开、拼写差异太大等）才用。
- 用了 `force` 的条目会在结果的 `forced` 里列出，汇报时给用户标 `⚡`。

### tags
- 话题标签，逗号分隔，0~3 个，如 `心理, 商业`。用于词库筛选。

### sentences[i]（句子）
- `text`：用户的原句，原样照抄（必须真实出现过）；长段落按句拆开，每句一个对象。
- `translation`：你给出的这一句的译文。
- `source`：书名 / 文章名 / 链接标题，不知道就省略。
- `items`：**只从这一句里**提取的词条，数组；没有值得记的就 `[]`。

## 4. 提交前自查

1. **每条 `expression` 都能在它所在那个对象的 `text` 里找到**（或其变形）；不是的话，挪到正确的句子或不记。只是变形对不上 → 加 `match`；确定来自这句但写不出 `match` → `force: true`。
2. `expression` 按规定形式书写，变形已在 `note` 里说明。
3. `meaning` 只解释句中义项。
4. `pattern` 是真正可迁移的结构，不是把整句照抄。
5. JSON 合法（引号、逗号、转义），用 `<<'EOF'` heredoc 传入，不要用中文引号。
6. 每句数量不超过偏好里的「每句上限」。

## 5. 示例

原句：*It was not until the company had exhausted every other option that it reluctantly turned to the government for a bailout.*

```json
{
  "sentences": [
    {
      "text": "It was not until the company had exhausted every other option that it reluctantly turned to the government for a bailout.",
      "translation": "直到公司用尽了其他所有办法，它才不情愿地向政府寻求纾困。",
      "items": [
        {"type": "pattern", "expression": "It is not until ... that ...", "meaning": "句型：直到……才……（强调句，可换时态）", "note": "强调 until 引导的时间状语；that 后用正常语序，不倒装", "tags": "写作"},
        {"type": "phrase", "expression": "turn to sb/sth for sth", "meaning": "向……寻求……", "note": "句中形式：turned to the government for a bailout", "tags": "商业"},
        {"type": "phrase", "expression": "exhaust every other option", "meaning": "用尽其他一切办法", "tags": "商业"},
        {"type": "word", "expression": "bailout", "meaning": "n. （政府对企业的）紧急纾困；a bailout of sb/sth", "ipa": "/ˈbeɪlaʊt/", "tags": "商业, 金融"},
        {"type": "word", "expression": "reluctantly", "meaning": "adv. 不情愿地；勉强地", "ipa": "/rɪˈlʌktəntli/"}
      ]
    }
  ]
}
```
