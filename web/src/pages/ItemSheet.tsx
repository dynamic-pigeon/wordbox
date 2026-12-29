import { useCallback, useEffect, useState } from 'react'
import { api } from '../api'
import type { Item, ItemInput, ItemType, ReviewLog } from '../types'
import { GRADE_LABEL, STATUS_LABEL, TYPE_LABEL, dueLabel, fmtTime, strength } from '../utils'
import { Empty, Highlight, SpeakButton } from '../components/Bits'
import { RetentionCurve } from '../components/Charts'
import { Segmented } from '../components/Controls'
import { Icon } from '../components/Icon'
import { Sheet } from '../components/Sheet'

const emptyForm = (it: Item): ItemInput => ({
  language: it.language,
  type: it.type,
  expression: it.expression,
  meaning: it.meaning,
  ipa: it.ipa ?? '',
  note: it.note ?? '',
  tags: it.tags ?? '',
})

export function ItemSheet({ id, onClose, navigate }: { id: number; onClose: () => void; navigate: (p: string) => void }) {
  const [data, setData] = useState<{ item: Item; logs: ReviewLog[] } | null>(null)
  const [err, setErr] = useState('')
  const [editing, setEditing] = useState(false)
  const [form, setForm] = useState<ItemInput | null>(null)
  const [saving, setSaving] = useState(false)
  const [confirmDelete, setConfirmDelete] = useState(false)

  const load = useCallback(async () => {
    setErr('')
    try {
      const r = await api.get<{ item: Item; logs: ReviewLog[] }>(`/api/items/${id}`)
      setData(r)
      setEditing(false)
      setConfirmDelete(false)
    } catch (e) {
      setErr((e as Error).message)
    }
  }, [id])

  useEffect(() => {
    setData(null)
    void load()
  }, [load])

  const act = useCallback(
    async (fn: () => Promise<unknown>, ok?: string) => {
      setSaving(true)
      try {
        await fn()
        if (ok) window.dispatchEvent(new CustomEvent('wordbox:toast', { detail: ok }))
        await load()
      } catch (e) {
        setErr((e as Error).message)
      } finally {
        setSaving(false)
      }
    },
    [load],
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

  if (err && !data) {
    return (
      <Sheet onClose={onClose} title="词条">
        <Empty title="无法加载" desc={err} />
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
  const examples = [...(it.examples ?? [])]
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
              <Segmented<ItemType>
                value={form.type}
                onChange={(v) => setForm({ ...form, type: v })}
                options={[
                  { value: 'word', label: '单词' },
                  { value: 'phrase', label: '搭配' },
                  { value: 'pattern', label: '句式' },
                ]}
              />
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
          {err && <p className="error">{err}</p>}
        </div>
      ) : (
        <>
          <div className="detail-head">
            <h1 className={`study-expression ${it.type}`}>{it.expression}</h1>
            {it.type === 'word' && it.ipa && (
              <div className="study-ipa">
                <span>{it.ipa}</span>
                <SpeakButton text={it.expression} />
              </div>
            )}
            {it.type !== 'word' && (
              <div className="study-ipa">
                <SpeakButton text={it.expression.replace(/\.\.\./g, 'blah')} />
              </div>
            )}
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
              <b>{dueLabel(it.due, it.status)}</b>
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

          {(it.sentence || examples.length > 0) && (
            <div className="section">
              <div className="section-title">例句 · {examples.length || 1}</div>
              {(examples.length ? examples : it.sentence ? [{ text: it.sentence.text, translation: it.sentence.translation, source: it.sentence.source, match: it.sentence_match }] : []).map((e, i) => (
                <div key={i} className="study-example">
                  <div className="hstack wrap">
                    <span style={{ flex: 1 }}>
                      <Highlight text={e.text} expression={it.expression} match={'match' in e ? e.match : undefined} />
                    </span>
                    <SpeakButton text={e.text} size={16} />
                    {'id' in e && (
                      <button
                        className="icon-btn plain"
                        title="删除例句"
                        aria-label="删除例句"
                        disabled={saving}
                        onClick={() => void act(() => api.del(`/api/examples/${e.id}`), '已删除例句')}
                        type="button"
                      >
                        <Icon name="xmark" size={14} />
                      </button>
                    )}
                  </div>
                  {e.translation && <div className="tr">{e.translation}</div>}
                  {e.source && <div className="tr muted">{e.source}</div>}
                </div>
              ))}
            </div>
          )}

          <div className="section">
            <div className="section-title">操作</div>
            <div className="actions">
              <button className="btn" onClick={() => {
                  setForm(emptyForm(it))
                  setEditing(true)
                }} type="button">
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
            {err && <p className="error">{err}</p>}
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
