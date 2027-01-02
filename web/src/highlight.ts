const FUNCTION_WORDS = new Set(['the', 'a', 'an', 'and', 'or', 'of', 'to', 'in', 'on', 'for', 'with', 'that', 'this', 'it', 'is', 'was', 'are', 'were', 'be', 'been', 'have', 'has', 'had', 'do', 'does', 'did', 'not'])

function isWordChar(c: string) {
  return /[\p{L}\p{N}]/u.test(c)
}

/** 在 text 里按词边界找 phrase（从 from 开始），返回起始下标 */
function indexOfWord(text: string, phrase: string, from: number) {
  const lower = text.toLowerCase()
  const needle = phrase.toLowerCase()
  let i = lower.indexOf(needle, from)
  while (i >= 0) {
    const before = i > 0 && isWordChar(text[i - 1])
    const after = i + needle.length < text.length && isWordChar(text[i + needle.length])
    if (!before && !after) return i
    i = lower.indexOf(needle, i + 1)
  }
  return -1
}

/** 把 needle 按 ... 拆成片段依次在句中找，返回从第一个片段开头到最后一个片段结尾的 span */
function spanFromNeedle(text: string, needle: string): [number, number] | null {
  const frags = needle.split(/\.\.\.|…/).map((f) => f.trim()).filter(Boolean)
  if (!frags.length) return null
  let pos = 0
  let start = -1
  let end = -1
  for (const f of frags) {
    const i = indexOfWord(text, f, pos)
    if (i < 0) return null
    if (start < 0) start = i
    end = i + f.length
    pos = end
  }
  return start >= 0 && end > start ? [start, end] : null
}

/** 规则变形兜底（ended ↔ end, footed ↔ foot）：按词干前缀依次找每个词 */
function fuzzySpan(text: string, expression: string): [number, number] | null {
  const words = expression
    .split(/\.\.\.|…|\bsb\/sth\b|\bsb\b|sth\b/)
    .flatMap((f) => f.split(/\s+/))
    .map((w) => w.replace(/^[^\p{L}\p{N}]+|[^\p{L}\p{N}]+$/gu, ''))
    .filter((w) => w.length >= 2 && !FUNCTION_WORDS.has(w.toLowerCase()))
  if (!words.length) return null
  const lower = text.toLowerCase()
  let pos = 0
  let start = -1
  let end = -1
  for (const w of words) {
    const stem = w.slice(0, Math.max(2, w.length - 3)).toLowerCase()
    let i = lower.indexOf(stem, pos)
    while (i >= 0 && i > 0 && isWordChar(text[i - 1])) i = lower.indexOf(stem, i + 1)
    if (i < 0) return null
    if (start < 0) start = i
    let j = i
    while (j < text.length && isWordChar(text[j])) j++
    end = j
    pos = j
  }
  return start >= 0 && end > start ? [start, end] : null
}

/** 把文本中出现的表达式高亮：优先 match（句中实际形式），其次表达本身（按 ... 分段），最后词干前缀兜底 */
export function splitHighlight(text: string, expression: string, match?: string | null): [string, string, string] | null {
  const m = match?.trim()
  const span = (m && spanFromNeedle(text, m)) || spanFromNeedle(text, expression.trim()) || fuzzySpan(text, expression)
  if (!span) return null
  return [text.slice(0, span[0]), text.slice(span[0], span[1]), text.slice(span[1])]
}
