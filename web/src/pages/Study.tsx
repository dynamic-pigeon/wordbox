import { useCallback, useEffect, useRef, useState } from 'react'
import { api } from '../api'
import type { Grade, Item, SchedConfig, Session, SessionItem, ShownExample } from '../types'
import { speak, strength } from '../utils'
import { Empty, Highlight, Keys, SpeakButton, TypeBadge } from '../components/Bits'
import { Icon } from '../components/Icon'
import { ProgressRing } from '../components/ProgressRing'
import { useLocalStorage } from '../hooks'

interface UndoEntry {
  logId: number
  grade: Grade
  itemId: number
  /** 这次评价让词今天不再出现（计入完成数） */
  counted: boolean
  /** 这次评价后词被重新排进队列 */
  again: boolean
  /** 这次是这个词今天第一次出现：计入认识 / 模糊 / 不认识（再练时的重复按键不算） */
  first: boolean
  /** 标记已掌握：撤销时把词放回队列 */
  mastered?: { item: SessionItem }
  persisted?: boolean
}

const GRADE_TEXT: Record<'new' | 'review', Record<Grade, string>> = {
  new: { know: '认识', fuzzy: '不确定', unknown: '不认识' },
  review: { know: '认识', fuzzy: '模糊', unknown: '忘记' },
}
/** 当天再练的间隔（单位：中间隔几张别的词）。把长期算法（SM-2 改良）的规则原样套到当天队列上：
 *  - 不认识 → 回到最短间隔（长期算法里 interval 清零、今天再练）
 *  - 认识但还剩次数 → 第一次 FIRST_GAP（相当于 FirstInterval），之后每次 ×EF（相当于 interval × ease）
 *  - 模糊 → 认识的间隔 × fuzzy_factor（和长期算法一致）
 *  - 整体 × (1 + 记忆持久度)：长期记忆越牢的词重学越快，当天盯得越松 */
const MIN_GAP = 2
const FIRST_GAP = 6

function requeueGap(grade: Grade, cur: SessionItem, after: Item, cfg: SchedConfig): number {
  const scale = 1 + strength(cur.origin_interval)
  const correct = Math.max(0, cfg.relearn_steps - after.remain_today) // 今天已答对几次
  const know = FIRST_GAP * scale * Math.pow(after.ease, Math.max(0, correct - 1))
  const gap = grade === 'unknown' ? MIN_GAP * scale : grade === 'fuzzy' ? know * cfg.fuzzy_factor : know
  return Math.max(1, Math.round(gap))
}

/** 硬规则（默默背单词式）：同一个词不连续出现两次。下一张恰好是刚答的词时，和后面第一张不同的词换位；只剩它自己就没办法。 */
function avoidImmediateRepeat(q: SessionItem[], next: number, justSeen: number): SessionItem[] {
  const cur = q[next]
  if (!cur || cur.id !== justSeen) return q
  const swapWith = q.findIndex((it, i) => i > next && it.id !== justSeen)
  if (swapWith < 0) return q
  const nq = q.slice()
  nq[next] = q[swapWith]
  nq[swapWith] = cur
  return nq
}

/** /api/session 返回前、以及旧版服务端没带 sched 时的兜底 */
const DEFAULT_SCHED: SchedConfig = { default_ease: 2.5, min_ease: 1.3, max_ease: 3, first_interval: 1, second_factor: 2, fuzzy_factor: 0.5, max_interval: 365, relearn_steps: 2 }

const SESSION_KEY = 'wordbox.session'

/** 学习进度只存"还没轮到的词的顺序"。词本身、是否再练、按钮预览都以下次 /api/session 返回的为准，这里只存 id。 */
interface SavedSession {
  today: string
  ids: number[]
}

function loadSavedSession(): SavedSession | null {
  try {
    const raw = localStorage.getItem(SESSION_KEY)
    return raw ? (JSON.parse(raw) as SavedSession) : null
  } catch {
    return null
  }
}

/** 把服务端重新算出来的队列按上次离开时的顺序排回去：上次之后在别处已处理掉的词自动丢掉，新出现的排到末尾。 */
function restoreOrder(items: SessionItem[], saved: SavedSession | null, today: string): SessionItem[] {
  if (!saved || saved.today !== today || saved.ids.length === 0) return items
  const byId = new Map(items.map((it) => [it.id, it]))
  const seen = new Set<number>()
  const head: SessionItem[] = []
  for (const id of saved.ids) {
    const it = byId.get(id)
    if (it && !seen.has(id)) {
      seen.add(id)
      head.push(it)
    }
  }
  if (head.length === 0) return items
  return [...head, ...items.filter((it) => !seen.has(it.id))]
}

export function Study({ navigate }: { navigate: (p: string) => void }) {
  const [queue, setQueue] = useState<SessionItem[]>([])
  const [idx, setIdx] = useState(0)
  const [phase, setPhase] = useState<'ask' | 'answer'>('ask')
  const [loading, setLoading] = useState(true)
  const [err, setErr] = useState('')
  const [counts, setCounts] = useState<Record<Grade, number>>({ know: 0, fuzzy: 0, unknown: 0 })
  const [done, setDone] = useState(0)
  const [undo, setUndo] = useState<UndoEntry[]>([])
  const [busy, setBusy] = useState(false)
  const [autoSpeak, setAutoSpeak] = useLocalStorage<boolean>('wordbox.autospeak', true)
  const [today, setToday] = useState('')
  const [sched, setSched] = useState<SchedConfig>(DEFAULT_SCHED)
  const idxRef = useRef(0)
  idxRef.current = idx

  /** resume：按上次离开时的顺序接着学；撤销到开头时传 false，让被撤销的词按服务端顺序回到队首。 */
  const load = useCallback(async (resume = true) => {
    setLoading(true)
    setErr('')
    try {
      const s = await api.get<Session>('/api/session')
      const items = restoreOrder(s.items, resume ? loadSavedSession() : null, s.today)
      setToday(s.today)
      setSched({ ...DEFAULT_SCHED, ...s.sched })
      setQueue(items)
      setIdx(0)
      setPhase('ask')
      setCounts({ know: s.grades?.know ?? 0, fuzzy: s.grades?.fuzzy ?? 0, unknown: s.grades?.unknown ?? 0 })
      setDone(s.done ?? 0)
      setUndo(
        s.last_log
          ? [{ logId: s.last_log.id, grade: s.last_log.grade, itemId: s.last_log.item_id, counted: false, again: false, first: false, persisted: true }]
          : [],
      )
    } catch (e) {
      setErr((e as Error).message)
    } finally {
      setLoading(false)
    }
  }, [])

  useEffect(() => {
    void load()
  }, [load])

  // 离开后回来还停在同一个词上：每次队列或位置变化就记下还没轮到的词的顺序
  useEffect(() => {
    if (loading || err) return
    try {
      const snapshot: SavedSession = { today, ids: queue.slice(idx).map((it) => it.id) }
      localStorage.setItem(SESSION_KEY, JSON.stringify(snapshot))
    } catch {
      /* ignore */
    }
  }, [queue, idx, loading, err, today])

  const current = queue[idx] ?? null
  const finished = !loading && !err && idx >= queue.length
  const remaining = queue.length - idx

  useEffect(() => {
    if (current && autoSpeak && current.type !== 'pattern') speak(current.expression)
  }, [current?.id, idx]) // eslint-disable-line react-hooks/exhaustive-deps

  const answer = useCallback(
    async (g: Grade) => {
      if (!current || phase !== 'answer' || busy) return
      setBusy(true)
      try {
        const res = await api.post<{ item: Item; log_id: number; again: boolean; preview: SessionItem['preview']; example?: ShownExample | null }>('/api/review', {
          item_id: current.id,
          grade: g,
        })
        const again = res.again
        const pos = idxRef.current + 1 + requeueGap(g, current, res.item, sched)
        setQueue((q) => {
          const nq = q.slice()
          if (again) {
            // 再练时用服务端新抽的那句例句
            const retry: SessionItem = { ...current, ...res.item, preview: res.preview, kind: 'review', first: false }
            if (res.example) {
              retry.sentence = res.example
              retry.sentence_match = res.example.match
            }
            nq.splice(Math.min(pos, nq.length), 0, retry)
          }
          return avoidImmediateRepeat(nq, idxRef.current + 1, current.id)
        })
        if (!again) setDone((d) => d + 1)
        setUndo((u) => [...u, { logId: res.log_id, grade: g, itemId: current.id, counted: !again, again, first: current.first }])
        if (current.first) setCounts((c) => ({ ...c, [g]: c[g] + 1 }))
        setPhase('ask')
        setIdx((i) => i + 1)
      } catch (e) {
        setErr((e as Error).message)
      } finally {
        setBusy(false)
      }
    },
    [current, phase, busy, sched],
  )

  const masterCurrent = useCallback(async () => {
    if (!current || busy) return
    setBusy(true)
    try {
      const res = await api.post<{ item: Item; log_id: number }>(`/api/items/${current.id}/status`, { status: 'mastered', from_study: true })
      setQueue((q) => q.filter((it) => it.id !== current.id))
      setDone((d) => d + 1)
      // 「太熟了」也算一次认识；服务端的 MasterFromStudy 会记一条 know 日志，重新打开后计数一致
      if (current.first) setCounts((c) => ({ ...c, know: c.know + 1 }))
      if (res.log_id) setUndo((u) => [...u, { logId: res.log_id, grade: 'know', itemId: current.id, counted: true, again: false, first: current.first, mastered: { item: current } }])
      setPhase('ask')
    } catch (e) {
      setErr((e as Error).message)
    } finally {
      setBusy(false)
    }
  }, [current, busy])

  const undoLast = useCallback(async () => {
    const last = undo[undo.length - 1]
    if (!last || busy) return
    const atStart = idxRef.current === 0
    if (atStart && !last.persisted) return
    setBusy(true)
    try {
      await api.post('/api/review/undo', { id: last.logId })
      if (atStart) {
        await load(false)
        return
      }
      setQueue((q) => {
        let nq = q.slice()
        if (last.again) {
          const p = nq.findIndex((it, i) => i >= idxRef.current && it.id === last.itemId)
          if (p >= 0) nq.splice(p, 1)
        }
        if (last.mastered) nq.splice(idxRef.current, 0, last.mastered.item)
        return nq
      })
      if (last.counted) setDone((d) => Math.max(0, d - 1))
      setUndo((u) => u.slice(0, -1))
      if (!last.persisted && last.first) setCounts((c) => ({ ...c, [last.grade]: Math.max(0, c[last.grade] - 1) }))
      setIdx((i) => i - 1)
      setPhase('answer')
    } catch (e) {
      setErr((e as Error).message)
    } finally {
      setBusy(false)
    }
  }, [undo, busy, load])

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const t = e.target as HTMLElement | null
      if (t && (t.tagName === 'INPUT' || t.tagName === 'TEXTAREA' || t.isContentEditable)) return
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'z') {
        e.preventDefault()
        void undoLast()
        return
      }
      if (e.key === 'Escape') {
        navigate('/')
        return
      }
      if (finished || loading || !current) return
      if (e.key === ' ' || e.key === 'Enter') {
        e.preventDefault()
        if (phase === 'ask') setPhase('answer')
        return
      }
      if (phase !== 'answer' || busy) return
      if (e.key === '1') void answer('unknown')
      else if (e.key === '2') void answer('fuzzy')
      else if (e.key === '3') void answer('know')
      else if (e.key.toLowerCase() === 'm') void masterCurrent()
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [phase, finished, loading, current, answer, undoLast, masterCurrent, busy, navigate])

  if (loading) return <Empty title="正在准备今日任务…" />
  if (err) return <Empty title="出错了" desc={err} action={<button className="btn" onClick={() => void load()} type="button">重试</button>} />

  if (finished) {
    const learned = counts.know + counts.fuzzy + counts.unknown
    return (
      <div className="study-done">
        <ProgressRing value={1} max={1} size={120} stroke={10}>
          <Icon name="check" size={36} />
        </ProgressRing>
        <h1>{learned === 0 ? '今天没有任务' : '今日任务完成'}</h1>
        {learned > 0 && (
          <div className="grade-summary">
            <div className="gs k">
              <b>{counts.know}</b>
              <span>认识</span>
            </div>
            <div className="gs f">
              <b>{counts.fuzzy}</b>
              <span>模糊</span>
            </div>
            <div className="gs u">
              <b>{counts.unknown}</b>
              <span>不认识</span>
            </div>
          </div>
        )}
        <div className="hstack" style={{ justifyContent: 'center' }}>
          <button className="btn btn-primary btn-lg" onClick={() => navigate('/')} type="button">
            回到首页
          </button>
          <button className="btn" onClick={() => navigate('/library')} type="button">
            查看词库
          </button>
        </div>
      </div>
    )
  }

  const total = done + remaining
  const progress = total === 0 ? 0 : (done / total) * 100
  const isNew = current.kind === 'new'
  const again = current.kind === 'review' && !current.first
  const labels = GRADE_TEXT[current.kind]

  return (
    <>
      <div className="study-top">
        <button className="icon-btn plain" onClick={() => navigate('/')} aria-label="退出学习" type="button">
          <Icon name="xmark" />
        </button>
        <div className="study-progress" aria-label={`进度 ${done}/${total}`}>
          <div style={{ width: `${progress}%` }} />
        </div>
        <span className="study-count">
          {done} / {total}
        </span>
        <button className="icon-btn plain" onClick={() => void undoLast()} disabled={undo.length === 0} aria-label="撤销上一次评价" type="button">
          <Icon name="undo" />
        </button>
        <button className={`icon-btn plain${autoSpeak ? '' : ' off'}`} onClick={() => setAutoSpeak(!autoSpeak)} aria-label="自动朗读" title="自动朗读" type="button">
          <Icon name="speaker" />
        </button>
      </div>

      {current && (
        <article className={`study-card${isNew ? ' is-new' : ''}`} key={`${current.id}-${idx}`}>
          <div className="study-kind hstack">
            <span className={`badge ${isNew ? 'today' : ''}`}>{isNew ? '新词' : again ? '复习 · 再练' : '复习'}</span>
            <TypeBadge type={current.type} />
          </div>
          <h1 className={`study-expression ${current.type}`}>{current.expression}</h1>
          {current.type === 'word' && current.ipa && (
            <div className="study-ipa">
              <span>{current.ipa}</span>
              <SpeakButton text={current.expression} />
            </div>
          )}
          {current.type !== 'word' && (
            <div className="study-ipa">
              <SpeakButton text={current.expression.replace(/\.\.\./g, 'blah')} />
            </div>
          )}

          {phase === 'ask' ? (
            <>
              {!isNew && <p className="study-hint">先回忆意思</p>}
              <button className="btn btn-primary btn-lg study-reveal" onClick={() => setPhase('answer')} type="button">
                查看释义 <Keys keys={['空格']} />
              </button>
            </>
          ) : (
            <div className="study-answer">
              <div className="study-meaning">{current.meaning || '（无释义）'}</div>
              {current.note && <div className="study-note">{current.note}</div>}
              {current.sentence && (
                <div className="study-example">
                  <div>
                    <Highlight text={current.sentence.text} expression={current.expression} match={current.sentence_match} />
                  </div>
                  {current.sentence.translation && <div className="tr">{current.sentence.translation}</div>}
                </div>
              )}
            </div>
          )}
        </article>
      )}

      {phase === 'answer' && current && (
        <>
          <div className="grade-row">
            {(['unknown', 'fuzzy', 'know'] as Grade[]).map((g, i) => (
              <button key={g} className={`grade grade-${g}`} onClick={() => void answer(g)} disabled={busy} type="button">
                <span className="grade-label">{labels[g]}</span>
                <span className="grade-sub">{current.preview[g]}</span>
                <Keys keys={[String(i + 1)]} />
              </button>
            ))}
          </div>
          <div className="study-foot">
            <span className="study-stats" title="今天每个词只算第一次评价">
              <b className="g-k">{counts.know}</b> 认识 · <b className="g-f">{counts.fuzzy}</b> 模糊 · <b className="g-u">{counts.unknown}</b> 不认识
            </span>
            <button className="btn btn-link small" onClick={() => void masterCurrent()} disabled={busy} type="button">
              太熟了 <Keys keys={['M']} />
            </button>
          </div>
        </>
      )}
      {phase === 'ask' && current && (
        <div className="study-foot">
          <span className="study-stats muted small">
            <Keys keys={['1', '2', '3']} /> 评价 · <Keys keys={['⌘Z']} /> 撤销
          </span>
          <span className="muted small">
            剩余 {remaining} · 新词 {queue.slice(idx).filter((x) => x.kind === 'new').length}
          </span>
        </div>
      )}
    </>
  )
}
