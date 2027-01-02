import { useCallback, useState } from 'react'
import { api } from '../api'
import type { Item, ItemInput, ItemType, ReviewLog } from '../types'
import { GRADE_LABEL, STATUS_LABEL, TYPE_LABEL, TYPE_OPTIONS, dueLabel, fmtTime } from '../format'
import { strength } from '../memory'
import { toast } from '../toast'
import { Empty, ExpressionHead, Highlight, SpeakButton } from '../components/Bits'
import { RetentionCurve } from '../components/Charts'
import { Segmented } from '../components/Controls'
import { Icon } from '../components/Icon'
import { Sheet } from '../components/Sheet'
import { useFetch, useToday, type Navigate } from '../hooks'

const emptyForm = (it: Item): ItemInput => ({
  language: it.language,
  type: it.type,
  expression: it.expression,
  meaning: it.meaning,
  ipa: it.ipa ?? '',
  note: it.note ?? '',
  tags: it.tags ?? '',
})

/** 例句区里的一行：examples 里的一条，或者一条都没有时退回主例句 */
interface ExampleView {
  key: string
  /** examples 行的 id；主例句没有，也就不能单独删 */
  id?: number
  text: string
  translation?: string
  source?: string
  match?: string
}

function exampleViews(it: Item): ExampleView[] {
  if (it.examples?.length) {
    return it.examples.map((e) => ({ key: `e${e.id}`, id: e.id, text: e.text, translation: e.translation, source: e.source, match: e.match }))
  }
  if (it.sentence) {
    return [{ key: 'main', text: it.sentence.text, translation: it.sentence.translation, source: it.sentence.source, match: it.sentence_match }]
  }
  return []
}

export function ItemSheet({ id, onClose, navigate }: { id: number; onClose: () => void; navigate: Navigate }) {
  const { data, error: loadErr, reload } = useFetch<{ item: Item; logs: ReviewLog[] }>(`/api/items/${id}`)
  const today = useToday()
  const [err, setErr] = useState('') // 保存 / 删除等操作失败的信息
  const [editing, setEditing] = useState(false)
  const [form, setForm] = useState<ItemInput | null>(null)
  const [saving, setSaving] = useState(false)
  const [confirmDelete, setConfirmDelete] = useState(false)
  const shownErr = err || loadErr

  /** 执行一个写操作，成功后重新加载并退出编辑 / 确认状态 */
  const act = useCallback(
    async (fn: () => Promise<unknown>, ok?: string) => {
      setSaving(true)
      setErr('')
      try {
        await fn()
        if (ok) toast.show(ok)
        if (await reload()) {
          setEditing(false)
          setConfirmDelete(false)
        }
      } catch (e) {
        setErr((e as Error).message)
      } finally {
        setSaving(false)
      }
    },
    [reload],
  )

  const save = async () => {
    if (!form) return
    await act(() => api.put(`/api/items/${id}`, form), '已保存')
  }

  const remove = async () => {
    await act(async () => {
      await api.del(`/api/items/${id}`)
      navigate('/library')
    }, '已删除')
  }

  if (shownErr && !data) {
    return (
      <Sheet onClose={onClose} title="词条">
        <Empty title="无法加载" desc={shownErr} />
      </Sheet>
    )
  }
  if (!data) {
    return (
      <Sheet onClose={onClose} title="词条">
        <div className="spinner" />
      </Sheet>
    )
  }
  const it = data.item
  const logs = data.logs ?? []
  const examples = exampleViews(it)
  const s = strength(it.interval)

  return (
    <Sheet onClose={onClose} title={`#${it.id} · ${TYPE_LABEL[it.type]}`}>
      {editing && form ? (
        <div className="edit-form">
          <div className="field">
            <label>表达</label>
            <input className="input" value={form.expression} onChange={(e) => setForm({ ...form, expression: e.target.value })} />
          </div>
          <div className="form-row">
            <div className="field">
              <label>类型</label>
              <Segmented<ItemType> value={form.type} onChange={(v) => setForm({ ...form, type: v })} options={TYPE_OPTIONS} />
            </div>
            <div className="field">
              <label>音标</label>
              <input className="input" value={form.ipa ?? ''} onChange={(e) => setForm({ ...form, ipa: e.target.value })} placeholder="/rɪˈzɪliənt/" />
            </div>
          </div>
          <div className="field">
            <label>释义</label>
            <input className="input" value={form.meaning} onChange={(e) => setForm({ ...form, meaning: e.target.value })} />
          </div>
          <div className="field">
            <label>笔记</label>
            <textarea className="input" rows={4} value={form.note ?? ''} onChange={(e) => setForm({ ...form, note: e.target.value })} />
          </div>
          <div className="field">
            <label>标签（逗号分隔）</label>
            <input className="input" value={form.tags ?? ''} onChange={(e) => setForm({ ...form, tags: e.target.value })} />
          </div>
          <div className="hstack">
            <button className="btn btn-primary" onClick={() => void save()} disabled={saving || !form.expression.trim()} type="button">
              保存
            </button>
            <button
              className="btn"
              onClick={() => {
                setEditing(false)
                setErr('')
              }}
              type="button"
            >
              取消
            </button>
          </div>
          {shownErr && <p className="error">{shownErr}</p>}
        </div>
      ) : (
        <>
          <div className="detail-head">
            <ExpressionHead expression={it.expression} type={it.type} ipa={it.ipa} />
            <div className="detail-meaning">{it.meaning}</div>
            {it.note && <div className="detail-note">{it.note}</div>}
            {it.tags && (
              <div className="tags">
                {it.tags
                  .split(/[,，]/)
                  .map((t) => t.trim())
                  .filter(Boolean)
                  .map((t) => (
                    <span key={t} className="badge">
                      #{t}
                    </span>
                  ))}
              </div>
            )}
          </div>

          <div className="stat-grid">
            <div className="stat">
              <b>{STATUS_LABEL[it.status]}</b>
              <span>状态</span>
            </div>
            <div className="stat">
              <b>{it.status === 'learning' ? `${it.interval} 天` : '—'}</b>
              <span>当前间隔</span>
            </div>
            <div className="stat">
              <b>{dueLabel(it.due, it.status, today)}</b>
              <span>下次复习</span>
            </div>
            <div className="stat">
              <b>{it.ease.toFixed(2)}</b>
              <span>难度因子 EF</span>
            </div>
            <div className="stat">
              <b>{it.repetitions}</b>
              <span>连续答对</span>
            </div>
            <div className="stat">
              <b>{it.lapses}</b>
              <span>遗忘次数</span>
            </div>
          </div>

          <div className="section">
            <div className="section-title hstack">
              记忆持久度 <span className="muted">{Math.round(s * 100)}%</span>
            </div>
            <div className="strength-bar">
              <div style={{ width: `${s * 100}%` }} />
            </div>
          </div>

          <div className="section">
            <div className="section-title">遗忘曲线</div>
            <RetentionCurve interval={it.interval} />
          </div>

          {examples.length > 0 && (
            <div className="section">
              <div className="section-title">例句 · {examples.length}</div>
              {examples.map((v) => (
                <div key={v.key} className="study-example">
                  <div className="hstack wrap">
                    <span style={{ flex: 1 }}>
                      <Highlight text={v.text} expression={it.expression} match={v.match} />
                    </span>
                    <SpeakButton text={v.text} size={16} />
                    {v.id !== undefined && (
                      <button className="icon-btn plain" title="删除例句" aria-label="删除例句" disabled={saving} onClick={() => void act(() => api.del(`/api/examples/${v.id}`), '已删除例句')} type="button">
                        <Icon name="xmark" size={14} />
                      </button>
                    )}
                  </div>
                  {v.translation && <div className="tr">{v.translation}</div>}
                  {v.source && <div className="tr muted">{v.source}</div>}
                </div>
              ))}
            </div>
          )}

          <div className="section">
            <div className="section-title">操作</div>
            <div className="actions">
              <button
                className="btn"
                onClick={() => {
                  setForm(emptyForm(it))
                  setEditing(true)
                }}
                type="button"
              >
                <Icon name="pencil" size={16} /> 编辑
              </button>
              {it.status === 'mastered' ? (
                <button className="btn" onClick={() => void act(() => api.post(`/api/items/${id}/status`, { status: 'learning' }), '已恢复学习')} disabled={saving} type="button">
                  <Icon name="refresh" size={16} /> 恢复学习
                </button>
              ) : (
                <button className="btn btn-success" onClick={() => void act(() => api.post(`/api/items/${id}/status`, { status: 'mastered' }), '已标记为已掌握')} disabled={saving} type="button">
                  <Icon name="star" size={16} /> 标记已掌握
                </button>
              )}
              {it.status === 'learning' && (
                <button className="btn" onClick={() => void act(() => api.post(`/api/items/${id}/due`), '已安排到今天')} disabled={saving} type="button">
                  <Icon name="clock" size={16} /> 今天复习
                </button>
              )}
              {it.status !== 'new' && (
                <button className="btn" onClick={() => void act(() => api.post(`/api/items/${id}/reset`), '已重置进度')} disabled={saving} type="button">
                  <Icon name="undo" size={16} /> 重置进度
                </button>
              )}
              {confirmDelete ? (
                <button className="btn btn-danger" onClick={() => void remove()} disabled={saving} type="button">
                  确认删除
                </button>
              ) : (
                <button className="btn btn-danger" onClick={() => setConfirmDelete(true)} disabled={saving} type="button">
                  <Icon name="trash" size={16} /> 删除
                </button>
              )}
            </div>
            {shownErr && <p className="error">{shownErr}</p>}
          </div>

          <div className="section">
            <div className="section-title">复习记录 · {it.review_count}</div>
            {logs.length === 0 ? (
              <p className="muted small">还没有复习过。</p>
            ) : (
              <ul className="log">
                {logs.map((l) => (
                  <li key={l.id}>
                    <span>
                      <span className={`log-grade ${l.grade}`}>{GRADE_LABEL[l.grade]}</span>
                      <span className="muted"> → {l.after.interval === 0 ? '今天再练' : `${l.after.interval} 天后`}</span>
                    </span>
                    <span className="muted">{fmtTime(l.reviewed_at)}</span>
                  </li>
                ))}
              </ul>
            )}
          </div>
        </>
      )}
    </Sheet>
  )
}
