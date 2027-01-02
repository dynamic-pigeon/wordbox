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
  const load = () => {
    voices = window.speechSynthesis.getVoices()
  }
  load()
  window.speechSynthesis.onvoiceschanged = load
}

/** 偏好的语音名（按顺序）。只在本地语音之间排序，Google 的网络语音永远排最后（国内连不上）。 */
const PREFERRED_VOICES = ['Microsoft Aria', 'Microsoft Jenny', 'Microsoft Zira', 'Microsoft David', 'Microsoft Mark', 'Samantha', 'Aria', 'Google US English']

/** 选声：同一语言的候选里，本地语音 > 偏好名单 > 其它；找不到精确 lang 就退到同种语言（en-US → en-GB）。 */
function pickVoice(lang: string): SpeechSynthesisVoice | undefined {
  const norm = (l: string) => l.replace('_', '-').toLowerCase()
  const want = norm(lang)
  const base = want.split('-')[0]
  const exact = voices.filter((v) => norm(v.lang) === want)
  const nearby = voices.filter((v) => norm(v.lang) !== want && norm(v.lang).startsWith(`${base}-`))
  const score = (v: SpeechSynthesisVoice) => {
    const idx = PREFERRED_VOICES.findIndex((p) => v.name.includes(p))
    return (v.localService ? 0 : 1000) + (idx === -1 ? 500 : idx)
  }
  return [...exact, ...nearby].sort((a, b) => score(a) - score(b))[0]
}

/**
 * Chrome / Edge 规定：页面至少被点过一次或按过一次键（sticky user activation）之前，speechSynthesis.speak() 一律 not-allowed，
 * 本地语音装得再全也没用。学习页一打开就自动读第一个词，那时还没人碰过页面，所以把没读出来的这句记下来，
 * 等用户第一次交互再补读。之后整个页面生命周期内都不会再被拦。
 */
let pendingSpeak: { text: string; lang: string } | null = null
let pendingArmed = false

function armPendingSpeak() {
  if (pendingArmed) return
  pendingArmed = true
  const onGesture = () => {
    window.removeEventListener('pointerdown', onGesture, true)
    window.removeEventListener('keydown', onGesture, true)
    pendingArmed = false
    // 延一拍：如果这次手势就是评分（1/2/3），接口很快换到下一个词并调用 speak() 把 pendingSpeak 清掉，就不会先冒出旧词的半个音
    window.setTimeout(() => {
      const p = pendingSpeak
      pendingSpeak = null
      if (p) speak(p.text, p.lang)
    }, 150)
  }
  window.addEventListener('pointerdown', onGesture, true)
  window.addEventListener('keydown', onGesture, true)
}

const SPEAK_ERRORS: Record<string, string> = {
  'not-allowed': '浏览器要求先点一下页面才允许朗读',
  'audio-busy': '音频设备被占用',
  'audio-hardware': '音频输出设备不可用',
  'language-unavailable': '浏览器没有这个语言的语音',
  'voice-unavailable': '语音不可用',
}

/** 挑到的只能是网络语音时的提示。Chrome / Edge 只在浏览器进程启动时扫描一次系统语音（OneCore），之后装的语音包要完全退出浏览器再开才看得见。 */
function networkVoiceNotice(v: SpeechSynthesisVoice): string {
  return `没有本地 ${v.lang} 语音可用，完全退出浏览器再开，或改用 Edge`
}

export function speak(text: string, lang = 'en-US') {
  if (!('speechSynthesis' in window)) return
  pendingSpeak = null // 新的一句来了，之前没读成的就不用补了
  const synth = window.speechSynthesis
  const u = new SpeechSynthesisUtterance(text)
  u.lang = lang
  u.rate = 0.95
  const v = pickVoice(lang)
  if (v) u.voice = v
  else if (voices.length) speakNotice(`没有 ${lang} 的语音，用浏览器默认语音朗读`)

  // 不再静默失败：出错，或 3 秒内还没开始朗读（网络语音连不上时 Chrome 常常一声不吭），都给出提示；只提示一次
  let started = false
  let settled = false
  let watchdog: number | undefined
  const fail = (reason?: string) => {
    if (settled) return
    settled = true
    window.clearTimeout(watchdog)
    speakNotice(reason ?? (v && !v.localService ? networkVoiceNotice(v) : '朗读没有反应，刷新页面或重启浏览器再试'))
  }
  u.onstart = () => {
    started = true
    window.clearTimeout(watchdog)
  }
  u.onend = () => {
    settled = true
    window.clearTimeout(watchdog)
  }
  u.onerror = (e) => {
    if (e.error === 'interrupted' || e.error === 'canceled') return // 我们自己 cancel() 掉的，不算错
    if (e.error === 'not-allowed') {
      pendingSpeak = { text, lang }
      armPendingSpeak()
    }
    fail(SPEAK_ERRORS[e.error] ? `朗读失败：${SPEAK_ERRORS[e.error]}` : undefined)
  }
  const go = () => {
    // 看门狗要在 speak() 之前设好：not-allowed 是在 speak() 内部同步回调的，否则 fail() 清不掉它，3 秒后会再弹一条误导性的提示
    watchdog = window.setTimeout(() => {
      if (!started) fail()
    }, 3000)
    synth.speak(u)
  }
  // Chrome 的 cancel() 是异步的，紧跟 speak() 会把新句子一起吞掉：只在确实有东西在读/排队时才 cancel，并延后一拍
  if (synth.speaking || synth.pending) {
    synth.cancel()
    window.setTimeout(go, 60)
  } else {
    go()
  }
}

export interface ToastAction {
  label: string
  onClick: () => void
}

export const toast = {
  show(message: string, action?: ToastAction) {
    window.dispatchEvent(new CustomEvent('wordbox:toast', { detail: { text: message, action } }))
  },
}

/** 朗读相关提示（没有可用语音、网络语音连不上等）：提示里可"这次学习不再提示"，设置里可永久关闭。 */
const SPEAK_NOTICE_PREF = 'wordbox.speakNotice'
let speakNoticeThisLoad = true

export function speakNoticeEnabled(): boolean {
  if (!speakNoticeThisLoad) return false
  try {
    return localStorage.getItem(SPEAK_NOTICE_PREF) !== 'false'
  } catch {
    return true
  }
}

/** 设置页用：永久开 / 关，存在浏览器里。 */
export function setSpeakNoticePref(enabled: boolean) {
  try {
    localStorage.setItem(SPEAK_NOTICE_PREF, JSON.stringify(enabled))
  } catch {
    /* ignore */
  }
}

function speakNotice(text: string) {
  if (!speakNoticeEnabled()) return
  toast.show(text, { label: '这次学习不再提示', onClick: () => {
    speakNoticeThisLoad = false
  } })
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
