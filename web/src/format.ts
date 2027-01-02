import type { Grade, ItemType, ItemStatus } from './types'

export const TYPE_LABEL: Record<ItemType, string> = { word: '单词', phrase: '搭配', pattern: '句式' }
export const STATUS_LABEL: Record<ItemStatus, string> = { new: '未学习', learning: '学习中', mastered: '已掌握' }
export const GRADE_LABEL: Record<Grade, string> = { unknown: '不认识', fuzzy: '模糊', know: '认识' }

/** 类型选择器 / 筛选器的选项，顺序固定 */
export const TYPE_OPTIONS = (Object.keys(TYPE_LABEL) as ItemType[]).map((value) => ({ value, label: TYPE_LABEL[value] }))

const pad = (n: number) => String(n).padStart(2, '0')

export function parseDay(s: string): Date {
  const [y, m, d] = s.split('-').map(Number)
  return new Date(y, (m || 1) - 1, d || 1)
}

export function dayStr(d: Date): string {
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`
}

export function daysBetween(from: string, to: string): number {
  return Math.round((parseDay(to).getTime() - parseDay(from).getTime()) / 86400000)
}

/** 相对学习日的到期文案。today 是服务端给的学习日，不用浏览器的时间自己算 */
export function dueLabel(due: string | undefined, status: ItemStatus, today: string): string {
  if (status === 'new') return '未开始'
  if (status === 'mastered') return '已掌握'
  if (!due || !today) return '—'
  const diff = daysBetween(today, due)
  if (diff < 0) return `已逾期 ${-diff} 天`
  if (diff === 0) return '今天'
  if (diff === 1) return '明天'
  if (diff < 30) return `${diff} 天后`
  return `${Math.round(diff / 30)} 个月后`
}

export function dueTone(due: string | undefined, status: ItemStatus, today: string): string {
  if (status !== 'learning' || !due || !today) return ''
  const diff = daysBetween(today, due)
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
