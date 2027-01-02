import { useCallback, useEffect, useReducer, useState } from 'react'
import { api } from '../api'
import type { Grade, Item, ReviewResponse, Session, SessionItem } from '../types'
import { speak } from '../speech'
import { Empty, ExpressionHead, Highlight, Keys, TypeBadge } from '../components/Bits'
import { Icon } from '../components/Icon'
import { ProgressRing } from '../components/ProgressRing'
import { useLocalStorage, type Navigate } from '../hooks'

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

/**
 * 当天的学习状态。队列、位置、阶段、计数、撤销栈总是一起变（答一次就是一次状态转移），
 * 所以放进一个 reducer 里，而不是散成十来个 useState 再靠 ref 同步。
 */
interface StudyState {
  queue: SessionItem[]
  idx: number
  phase: 'ask' | 'answer'
  counts: Record<Grade, number>
  done: number
  undo: UndoEntry[]
  today: string
}

type StudyAction =
  | { type: 'load'; session: Session; saved: SavedSession | null }
  | { type: 'reveal' }
  | { type: 'answer'; grade: Grade; itemId: number; first: boolean; res: ReviewResponse }
  | { type: 'master'; itemId: number; first: boolean; logId: number; item: SessionItem }
  | { type: 'undo'; entry: UndoEntry }

function reducer(s: StudyState, a: StudyAction): StudyState {
  switch (a.type) {
    case 'load': {
      const sess = a.session
      return {
        queue: restoreOrder(sess.items, a.saved, sess.today),
        idx: 0,
        phase: 'ask',
        counts: { know: sess.grades?.know ?? 0, fuzzy: sess.grades?.fuzzy ?? 0, unknown: sess.grades?.unknown ?? 0 },
        done: sess.done ?? 0,
        // 重新打开：最近一次评价可以撤销，但计数不动
        undo: sess.last_log
          ? [{ logId: sess.last_log.id, grade: sess.last_log.grade, itemId: sess.last_log.item_id, counted: false, again: false, first: false, persisted: true }]
          : [],
        today: sess.today,
      }
    }
    case 'reveal':
      return s.phase === 'ask' ? { ...s, phase: 'answer' } : s
    case 'answer': {
      const { res, grade, itemId, first } = a
      let queue = s.queue
      if (res.again) {
        // 再练时用服务端新抽的那句例句；插回队列的位置（中间隔几张）由服务端按长期算法算好
        const retry: SessionItem = { ...s.queue[s.idx], ...res.item, preview: res.preview, kind: 'review', first: false }
        if (res.example) {
          retry.sentence = res.example
          retry.sentence_match = res.example.match
        }
        queue = s.queue.slice()
        queue.splice(Math.min(s.idx + 1 + res.gap, queue.length), 0, retry)
      }
      queue = avoidImmediateRepeat(queue, s.idx + 1, itemId)
      return {
        ...s,
        queue,
        idx: s.idx + 1,
        phase: 'ask',
        done: res.again ? s.done : s.done + 1,
        counts: first ? { ...s.counts, [grade]: s.counts[grade] + 1 } : s.counts,
        undo: [...s.undo, { logId: res.log_id, grade, itemId, counted: !res.again, again: res.again, first }],
      }
    }
    case 'master':
      return {
        ...s,
        // 只拿掉当前这张和后面还没轮到的同一张卡（再练时同一个词在队列里可能有两份），已经答过的留在原位。
        // 这样当前位置不用动，下一张自然顶上来
        queue: s.queue.filter((it, i) => i < s.idx || it.id !== a.itemId),
        phase: 'ask',
        done: s.done + 1,
        // 「太熟了」也算一次认识；服务端的 MasterFromStudy 会记一条 know 日志，重新打开后计数一致
        counts: a.first ? { ...s.counts, know: s.counts.know + 1 } : s.counts,
        undo: a.logId ? [...s.undo, { logId: a.logId, grade: 'know', itemId: a.itemId, counted: true, again: false, first: a.first, mastered: { item: a.item } }] : s.undo,
      }
    case 'undo': {
      const last = a.entry
      const queue = s.queue.slice()
      if (last.again) {
        const p = queue.findIndex((it, i) => i >= s.idx && it.id === last.itemId)
        if (p >= 0) queue.splice(p, 1)
      }
      if (last.mastered) queue.splice(s.idx, 0, last.mastered.item)
      return {
        ...s,
        queue,
        // 撤销"太熟了"：那张卡放回当前位置，位置不动；撤销评价：退回刚答的那张
        idx: last.mastered ? s.idx : s.idx - 1,
        phase: 'answer',
        done: last.counted ? Math.max(0, s.done - 1) : s.done,
        undo: s.undo.slice(0, -1),
        counts: !last.persisted && last.first ? { ...s.counts, [last.grade]: Math.max(0, s.counts[last.grade] - 1) } : s.counts,
      }
    }
  }
}

const initialState: StudyState = { queue: [], idx: 0, phase: 'ask', counts: { know: 0, fuzzy: 0, unknown: 0 }, done: 0, undo: [], today: '' }

export function Study({ navigate }: { navigate: Navigate }) {
  const [state, dispatch] = useReducer(reducer, initialState)
  const { queue, idx, phase, counts, done, undo, today } = state
  const [loading, setLoading] = useState(true)
  const [err, setErr] = useState('')
  // 有请求在途：挡住重复提交。这是异步的事，reducer 管不了，所以单独一个 state
  const [busy, setBusy] = useState(false)
  const [autoSpeak, setAutoSpeak] = useLocalStorage<boolean>('wordbox.autospeak', true)

  /** resume：按上次离开时的顺序接着学；撤销到开头时传 false，让被撤销的词按服务端顺序回到队首。 */
  const load = useCallback(async (resume = true) => {
    setLoading(true)
    setErr('')
    try {
      const session = await api.get<Session>('/api/session')
      dispatch({ type: 'load', session, saved: resume ? loadSavedSession() : null })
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

  // 换了一张卡片就读一遍。依赖故意只写卡片 id 和位置（撤销后同一张卡会再读一次），朗读开关变了不重读
  const cardId = current?.id
  useEffect(() => {
    if (current && autoSpeak && current.type !== 'pattern') speak(current.expression)
  }, [cardId, idx])

  const answer = useCallback(
    async (g: Grade) => {
      if (!current || phase !== 'answer' || busy) return
      setBusy(true)
      try {
        const res = await api.post<ReviewResponse>('/api/review', { item_id: current.id, grade: g })
        dispatch({ type: 'answer', grade: g, itemId: current.id, first: current.first, res })
      } catch (e) {
        setErr((e as Error).message)
      } finally {
        setBusy(false)
      }
    },
    [current, phase, busy],
  )

  const masterCurrent = useCallback(async () => {
    if (!current || busy) return
    setBusy(true)
    try {
      const res = await api.post<{ item: Item; log_id: number }>(`/api/items/${current.id}/status`, { status: 'mastered', from_study: true })
      dispatch({ type: 'master', itemId: current.id, first: current.first, logId: res.log_id, item: current })
    } catch (e) {
      setErr((e as Error).message)
    } finally {
      setBusy(false)
    }
  }, [current, busy])

  const undoLast = useCallback(async () => {
    const last = undo[undo.length - 1]
    if (!last || busy) return
    const atStart = idx === 0
    if (atStart && !last.persisted) return
    setBusy(true)
    try {
      await api.post('/api/review/undo', { id: last.logId })
      if (atStart) {
        await load(false)
        return
      }
      dispatch({ type: 'undo', entry: last })
    } catch (e) {
      setErr((e as Error).message)
    } finally {
      setBusy(false)
    }
  }, [undo, idx, busy, load])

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
        dispatch({ type: 'reveal' })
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
          <ExpressionHead expression={current.expression} type={current.type} ipa={current.ipa} />

          {phase === 'ask' ? (
            <>
              {!isNew && <p className="study-hint">先回忆意思</p>}
              <button className="btn btn-primary btn-lg study-reveal" onClick={() => dispatch({ type: 'reveal' })} type="button">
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
