# 提取规则

## 1. 判断是否值得记录

目标：用户在通过阅读 / 翻译学外语（默认英语），希望下次能**认出并主动运用**这些表达。记录的标准是：

> 用户下次看到可能不认识，或者认识但**不会用**的表达。

- 难度门槛以 `wordbox prefs` 里的「难度门槛」为准（初始为 **B2 及以上**：CET-6 / 考研 / 雅思 6.5+）。门槛为 B2 时跳过 CET-4 以下的基础词（take、important、provide ……）。
- 每句数量以偏好里的「每句上限」为准（初始 6），绝对上限 8。**宁缺毋滥**：没有值得记的就写 0 条，不要为了凑数硬凑。
- 偏好里的「重点」决定优先级（初始：搭配 > 句式 > 单词），「不记录」里的类别一律跳过，「话题」里的内容可以适当多挑。
- 优先级：**地道搭配 / 句式 > 生词**。用户往往认识每个词却写不出这个句子，这类表达最有价值。
- 同一个 payload 内不要重复；同一表达在不同句子里再次出现时可以再次提交（CLI 会合并并追加例句），但基础词不要反复提交。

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

### tags
- 话题标签，逗号分隔，0~3 个，如 `心理, 商业`。用于词库筛选。

### sentence
- `text`：用户的原句（必须真实出现过）；长段落截取含该表达的那一句。
- `translation`：你给出的译文。
- `source`：书名 / 文章名 / 链接标题，不知道就省略。

## 4. 提交前自查

1. `expression` 与原句能对应上，变形已在 `note` 里说明。
2. `meaning` 只解释句中义项。
3. `pattern` 是真正可迁移的结构，不是把整句照抄。
4. JSON 合法（引号、逗号、转义），用 `<<'EOF'` heredoc 传入，不要用中文引号。
5. 数量在 0~8 条之间。

## 5. 示例

原句：*It was not until the company had exhausted every other option that it reluctantly turned to the government for a bailout.*

```json
{
  "sentence": {
    "text": "It was not until the company had exhausted every other option that it reluctantly turned to the government for a bailout.",
    "translation": "直到公司用尽了其他所有办法，它才不情愿地向政府寻求纾困。"
  },
  "items": [
    {"type": "pattern", "expression": "It is not until ... that ...", "meaning": "句型：直到……才……（强调句，可换时态）", "note": "强调 until 引导的时间状语；that 后用正常语序，不倒装", "tags": "写作"},
    {"type": "phrase", "expression": "turn to sb/sth for sth", "meaning": "向……寻求……", "note": "句中形式：turned to the government for a bailout", "tags": "商业"},
    {"type": "phrase", "expression": "exhaust every other option", "meaning": "用尽其他一切办法", "tags": "商业"},
    {"type": "word", "expression": "bailout", "meaning": "n. （政府对企业的）紧急纾困；a bailout of sb/sth", "ipa": "/ˈbeɪlaʊt/", "tags": "商业, 金融"},
    {"type": "word", "expression": "reluctantly", "meaning": "adv. 不情愿地；勉强地", "ipa": "/rɪˈlʌktəntli/"}
  ]
}
```
