import { useCallback, useEffect, useRef, useState } from 'react'
import { api } from '../api'
import type { Grade, Item, Session, SessionItem } from '../types'
import { GRADE_LABEL, speak } from '../utils'
import { Empty, Highlight, Keys, SpeakButton, TypeBadge } from '../components/Bits'
import { Icon } from '../components/Icon'
import { ProgressRing } from '../components/ProgressRing'
import { useLocalStorage } from '../hooks'

interface UndoEntry {
  logId: number
  grade: Grade
  requeued: boolean
  itemId: number
  /** 来自上次会话的最后一次评价（重新打开后仍可撤销） */
  persisted?: boolean
}

const REQUEUE_GAP = 3

export function Study({ navigate }: { navigate: (p: string) => void }) {
  const [queue, setQueue] = useState<SessionItem[]>([])
  const [idx, setIdx] = useState(0)
  const [phase, setPhase] = useState<'ask' | 'answer'>('ask')
  const [loading, setLoading] = useState(true)
  const [err, setErr] = useState('')
  const [counts, setCounts] = useState<Record<Grade, number>>({ know: 0, fuzzy: 0, unknown: 0 })
  const [today, setToday] = useState({ done: 0 })
  const [undo, setUndo] = useState<UndoEntry[]>([])
  const [busy, setBusy] = useState(false)
  const [autoSpeak, setAutoSpeak] = useLocalStorage<boolean>('wordbox.autospeak', true)
  const idxRef = useRef(0)
  idxRef.current = idx

  const load = useCallback(async () => {
    setLoading(true)
    setErr('')
    try {
      const s = await api.get<Session>('/api/session')
      setQueue(s.items)
      setIdx(0)
      setPhase('ask')
      // 进度从数据库里今天的记录恢复：重开后继续上次的位置
      const grades = { know: s.grades?.know ?? 0, fuzzy: s.grades?.fuzzy ?? 0, unknown: s.grades?.unknown ?? 0 }
      setCounts(grades)
      setToday({ done: s.done ?? 0 })
      setUndo(
        s.last_log
          ? [{ logId: s.last_log.id, grade: s.last_log.grade, requeued: s.last_log.grade === 'unknown', itemId: s.last_log.item_id, persisted: true }]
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

  const current = queue[idx] ?? null
  const finished = !loading && !err && idx >= queue.length

  // 新卡出现时自动朗读
  useEffect(() => {
    if (current && autoSpeak && current.type !== 'pattern') speak(current.expression)
  }, [current?.id, idx]) // eslint-disable-line react-hooks/exhaustive-deps

  const answer = useCallback(
    async (g: Grade) => {
      if (!current || phase !== 'answer' || busy) return
      setBusy(true)
      try {
        const res = await api.post<{ item: Item; log_id: number }>('/api/review', { item_id: current.id, grade: g })
        const requeued = g === 'unknown'
        const pos = idxRef.current + 1 + REQUEUE_GAP
        setQueue((q) => {
          if (!requeued) return q
          const nq = q.slice()
          nq.splice(Math.min(pos, nq.length), 0, { ...current, ...res.item, kind: 'review' })
          return nq
        })
        setUndo((u) => [...u, { logId: res.log_id, grade: g, requeued, itemId: current.id }])
        setCounts((c) => ({ ...c, [g]: c[g] + 1 }))
        setPhase('ask')
        setIdx((i) => i + 1)
      } catch (e) {
        setErr((e as Error).message)
      } finally {
        setBusy(false)
      }
    },
    [current, phase, busy],
  )

  const undoLast = useCallback(async () => {
    const last = undo[undo.length - 1]
    if (!last || busy) return
    const atStart = idxRef.current === 0
    if (atStart && !last.persisted) return
    setBusy(true)
    try {
      await api.post('/api/review/undo', { id: last.logId })
      if (atStart) {
        // 撤销的是上次会话的最后一次评价：被撤销的词会重新回到队列，整体重新拉取
        await load()
        return
      }
      setQueue((q) => {
        let nq = q.slice()
        if (last.requeued) {
          const p = nq.findIndex((it, i) => i >= idxRef.current && it.id === last.itemId)
          if (p >= 0) nq.splice(p, 1)
        }
        return nq
      })
      setUndo((u) => u.slice(0, -1))
      setCounts((c) => ({ ...c, [last.grade]: Math.max(0, c[last.grade] - 1) }))
      setIdx((i) => i - 1)
      setPhase('answer')
    } catch (e) {
      setErr((e as Error).message)
    } finally {
      setBusy(false)
    }
  }, [undo, busy, load])

  const masterCurrent = useCallback(async () => {
    if (!current || busy) return
    setBusy(true)
    try {
      await api.post(`/api/items/${current.id}/status`, { status: 'mastered' })
      setQueue((q) => q.filter((it) => it.id !== current.id))
      setPhase('ask')
    } catch (e) {
      setErr((e as Error).message)
    } finally {
      setBusy(false)
    }
  }, [current, busy])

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
        <p>{learned === 0 ? '词库里没有待复习的内容，新词也会按每日上限出现。去读点东西，让 AI 帮你记录吧。' : `今天评价 ${learned} 次。明天记得回来看看，遗忘曲线在等你。`}</p>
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

  // x / y 中的 x 包含今天已作答的次数，重新打开不会归零
  const pos = today.done + idx
  const total = today.done + queue.length
  const progress = total === 0 ? 0 : (pos / total) * 100

  return (
    <>
      <div className="study-top">
        <button className="icon-btn plain" onClick={() => navigate('/')} aria-label="退出学习" type="button">
          <Icon name="xmark" />
        </button>
        <div className="study-progress" aria-label={`进度 ${pos}/${total}`}>
          <div style={{ width: `${progress}%` }} />
        </div>
        <span className="study-count">
          {pos} / {total}
        </span>
        <button className="icon-btn plain" onClick={() => void undoLast()} disabled={undo.length === 0} aria-label="撤销上一次评价" type="button">
          <Icon name="undo" />
        </button>
        <button className={`icon-btn plain${autoSpeak ? '' : ' off'}`} onClick={() => setAutoSpeak(!autoSpeak)} aria-label="自动朗读" title="自动朗读" type="button">
          <Icon name="speaker" />
        </button>
      </div>

      {current && (
        <article className="study-card" key={`${current.id}-${idx}`}>
          <div className="study-kind hstack">
            <span className={`badge ${current.kind === 'new' ? 'today' : ''}`}>{current.kind === 'new' ? '新词' : '复习'}</span>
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
              <p className="study-hint">先回忆意思，再查看答案</p>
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
                <span className="grade-label">{GRADE_LABEL[g]}</span>
                <span className="grade-sub">{current.preview[g]}</span>
                <Keys keys={[String(i + 1)]} />
              </button>
            ))}
          </div>
          <div className="study-foot">
            <span className="study-stats" title="今天的累计">
              <b className="g-k">{counts.know}</b> 认识 · <b className="g-f">{counts.fuzzy}</b> 模糊 · <b className="g-u">{counts.unknown}</b> 不认识
            </span>
            <button className="btn btn-link small" onClick={() => void masterCurrent()} disabled={busy} type="button">
              太熟了，标记已掌握 <Keys keys={['M']} />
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
            剩余 {queue.length - idx} · 新词 {queue.slice(idx).filter((x) => x.kind === 'new').length}
          </span>
        </div>
      )}
    </>
  )
}
