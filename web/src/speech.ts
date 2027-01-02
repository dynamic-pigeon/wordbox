/**
 * 朗读。优先本地语音：Google 的网络语音在国内连不上会静默失败，所以出错或 3 秒没出声都要提示。
 * Chrome / Edge 还要求页面至少被点过或按过一次键才允许 speak()，没读出来的句子先记下，等用户交互再补读。
 */
import { toast } from './toast'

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
  toast.show(text, {
    label: '这次学习不再提示',
    onClick: () => {
      speakNoticeThisLoad = false
    },
  })
}
