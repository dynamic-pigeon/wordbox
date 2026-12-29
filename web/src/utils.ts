import type { Grade, ItemType, ItemStatus } from './types'

export const TYPE_LABEL: Record<ItemType, string> = { word: '单词', phrase: '搭配', pattern: '句式' }
export const STATUS_LABEL: Record<ItemStatus, string> = { new: '未学习', learning: '学习中', mastered: '已掌握' }
export const GRADE_LABEL: Record<Grade, string> = { unknown: '不认识', fuzzy: '模糊', know: '认识' }

const pad = (n: number) => String(n).padStart(2, '0')

export function parseDay(s: string): Date {
  const [y, m, d] = s.split('-').map(Number)
  return new Date(y, (m || 1) - 1, d || 1)
}

export function dayStr(d: Date): string {
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`
}

export function todayStr(): string {
  return dayStr(new Date())
}

export function daysBetween(from: string, to: string): number {
  return Math.round((parseDay(to).getTime() - parseDay(from).getTime()) / 86400000)
}

/** 相对今天的到期文案 */
export function dueLabel(due: string | undefined, status: ItemStatus): string {
  if (status === 'new') return '未开始'
  if (status === 'mastered') return '已掌握'
  if (!due) return '—'
  const diff = daysBetween(todayStr(), due)
  if (diff < 0) return `已逾期 ${-diff} 天`
  if (diff === 0) return '今天'
  if (diff === 1) return '明天'
  if (diff < 30) return `${diff} 天后`
  return `${Math.round(diff / 30)} 个月后`
}

export function dueTone(due: string | undefined, status: ItemStatus): string {
  if (status !== 'learning' || !due) return ''
  const diff = daysBetween(todayStr(), due)
  if (diff < 0) return 'overdue'
  if (diff === 0) return 'today'
  return ''
}

export function fmtTime(iso: string | undefined): string {
  if (!iso) return ''
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return iso
  return `${d.getMonth() + 1}月${d.getDate()}日 ${pad(d.getHours())}:${pad(d.getMinutes())}`
}

export function fmtDateCN(date: string): string {
  const d = parseDay(date)
  const w = ['周日', '周一', '周二', '周三', '周四', '周五', '周六'][d.getDay()]
  return `${d.getFullYear()}年${d.getMonth() + 1}月${d.getDate()}日 ${w}`
}

export function fmtDayShort(date: string): string {
  const d = parseDay(date)
  return `${d.getMonth() + 1}/${d.getDate()}`
}

export function pct(v: number): string {
  return `${Math.round(v * 100)}%`
}

/** 记忆持久度 0~1 */
export function strength(interval: number): number {
  return 1 - Math.exp(-interval / 60)
}

/** 遗忘曲线：t 天后的保持率 */
export function retention(interval: number, t: number): number {
  const s = interval > 0 ? interval / 0.10536 : 1
  return Math.exp(-t / s)
}

let voices: SpeechSynthesisVoice[] = []
if ('speechSynthesis' in window) {
  voices = window.speechSynthesis.getVoices()
  window.speechSynthesis.onvoiceschanged = () => {
    voices = window.speechSynthesis.getVoices()
  }
}

export function speak(text: string, lang = 'en-US') {
  if (!('speechSynthesis' in window)) return
  const synth = window.speechSynthesis
  synth.cancel()
  const u = new SpeechSynthesisUtterance(text)
  u.lang = lang
  u.rate = 0.95
  const preferred = ['Samantha', 'Aria', 'Google US English', 'Microsoft Zira', 'Microsoft Aria', 'Jenny']
  const en = voices.filter((v) => v.lang.replace('_', '-').toLowerCase().startsWith(lang.toLowerCase()))
  const v =
    en.find((x) => preferred.some((p) => x.name.includes(p))) ??
    en.find((x) => x.default) ??
    en[0]
  if (v) u.voice = v
  synth.speak(u)
}

export const toast = {
  show(message: string) {
    window.dispatchEvent(new CustomEvent('wordbox:toast', { detail: message }))
  },
}

export function downloadUrl(url: string) {
  const a = document.createElement('a')
  a.href = url
  a.download = ''
  document.body.appendChild(a)
  a.click()
  a.remove()
}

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
    .split(/\.\.\.|…|\bsb\/sth\b|\bsb\b|sth\b/)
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
