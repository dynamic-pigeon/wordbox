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

/** 把文本中出现的表达式高亮（大小写不敏感） */
export function splitHighlight(text: string, expression: string): [string, string, string] | null {
  const needle = expression.trim()
  if (!needle || needle.includes('...')) return null
  const i = text.toLowerCase().indexOf(needle.toLowerCase())
  if (i < 0) return null
  return [text.slice(0, i), text.slice(i, i + needle.length), text.slice(i + needle.length)]
}
