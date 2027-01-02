import { useEffect, useRef, useState } from 'react'
import { api, exportUrl, UNAUTHORIZED_EVENT } from '../api'
import type { ItemType, Preferences, SchedConfig, Settings as SettingsT } from '../types'
import { downloadUrl, fmtTime, setSpeakNoticePref, speakNoticeEnabled, toast } from '../utils'
import { Empty, Keys, Spinner, TypeBadge } from '../components/Bits'
import { Icon } from '../components/Icon'
import { Segmented, Stepper, Toggle } from '../components/Controls'

const schedFields: { key: keyof SchedConfig; label: string; desc: string; step: number; digits?: number }[] = [
  { key: 'default_ease', label: '初始难度因子', desc: '新词的 EF，默认 2.5', step: 0.1, digits: 1 },
  { key: 'min_ease', label: '难度下限', desc: 'EF 最低值，默认 1.3', step: 0.1, digits: 1 },
  { key: 'max_ease', label: '难度上限', desc: 'EF 最高值，默认 3.0', step: 0.1, digits: 1 },
  { key: 'first_interval', label: '首次间隔', desc: '新词第一次「认识」后的天数', step: 1 },
  { key: 'second_factor', label: '第二次间隔系数', desc: '第二次间隔 = EF × 该值，默认 2（即约 5 天）', step: 0.1, digits: 1 },
  { key: 'fuzzy_factor', label: '「模糊」间隔比例', desc: '模糊的间隔 = 认识的间隔 × 该值，默认 0.5', step: 0.05, digits: 2 },
  { key: 'max_interval', label: '最长间隔', desc: '天，默认 365', step: 10 },
  { key: 'relearn_steps', label: '不认识后再答对', desc: '几次才在今天不再出现，默认 2', step: 1 },
]

export function Settings() {
  const [st, setSt] = useState<SettingsT | null>(null)
  const [db, setDb] = useState('')
  const [dataDir, setDataDir] = useState('')
  const [me, setMe] = useState('')
  const [err, setErr] = useState('')
  const [saving, setSaving] = useState(false)
  const fileRef = useRef<HTMLInputElement>(null)
  const [prefs, setPrefs] = useState<Preferences | null>(null)
  const [prefsSaved, setPrefsSaved] = useState<Preferences | null>(null)
  const [noteDraft, setNoteDraft] = useState('')
  const [manual, setManual] = useState<{
    type: ItemType
    expression: string
    meaning: string
    ipa: string
    note: string
    tags: string
    sentence: string
    translation: string
  }>({
    type: 'word',
    expression: '',
    meaning: '',
    ipa: '',
    note: '',
    tags: '',
    sentence: '',
    translation: '',
  })
  const [speakNotice, setSpeakNotice] = useState(speakNoticeEnabled)

  useEffect(() => {
    Promise.all([api.get<SettingsT>('/api/settings'), api.me(), api.get<Preferences>('/api/prefs')])
      .then(([s, m, p]) => {
        setSt(s)
        setDb(m.db)
        setDataDir(m.data_dir)
        setMe(m.username)
        setPrefs(p)
        setPrefsSaved(p)
      })
      .catch((e: Error) => setErr(e.message))
  }, [])

  if (err && !st) return <Empty title="无法加载" desc={err} />
  if (!st) return <Spinner />

  const save = async (next: SettingsT) => {
    setSt(next)
    setSaving(true)
    try {
      const saved = await api.put<SettingsT>('/api/settings', next)
      setSt(saved)
    } catch (e) {
      toast.show(`保存失败：${(e as Error).message}`)
    } finally {
      setSaving(false)
    }
  }

  const setSched = (key: keyof SchedConfig, value: number) => save({ ...st, sched: { ...st.sched, [key]: value } })

  const onImport = async (file: File) => {
    try {
      const text = await file.text()
      const r = await api.post<{ added: number; merged: number }>('/api/import', JSON.parse(text))
      toast.show(`导入完成：新增 ${r.added}，已存在 ${r.merged}`)
    } catch (e) {
      toast.show(`导入失败：${(e as Error).message}`)
    }
  }

  const savePrefs = async () => {
    if (!prefs) return
    setSaving(true)
    try {
      const saved = await api.put<Preferences>('/api/prefs', prefs)
      setPrefs(saved)
      setPrefsSaved(saved)
      toast.show('偏好已保存')
    } catch (e) {
      toast.show(`保存失败：${(e as Error).message}`)
    } finally {
      setSaving(false)
    }
  }

  const addManual = async () => {
    if (!manual.expression.trim()) return
    try {
      await api.post('/api/items', {
        sentences: [
          {
            text: manual.sentence.trim(),
            translation: manual.translation.trim() || undefined,
            items: [
              {
                type: manual.type,
                expression: manual.expression.trim(),
                meaning: manual.meaning.trim(),
                ipa: manual.ipa.trim() || undefined,
                note: manual.note.trim() || undefined,
                tags: manual.tags.trim() || undefined,
              },
            ],
          },
        ],
      })
      toast.show('已添加')
      setManual({ ...manual, expression: '', meaning: '', ipa: '', note: '', sentence: '', translation: '' })
    } catch (e) {
      toast.show(`添加失败：${(e as Error).message}`)
    }
  }

  return (
    <>
      <header className="page-head">
        <h1 className="title">设置</h1>
        <p className="muted">每日节奏、算法参数与数据</p>
      </header>

      <section className="card">
        <div className="settings-row">
          <div>
            <div className="settings-title">每日总量上限</div>
            <div className="desc">复习 + 新学合计不超过；0 表示不限。到期复习优先，余额再分给新词</div>
          </div>
          <Stepper value={st.daily_total} onChange={(v) => void save({ ...st, daily_total: v })} min={0} max={1000} ariaLabel="每日总量上限" />
        </div>
        <div className="settings-row">
          <div>
            <div className="settings-title">每日新词</div>
            <div className="desc">每天从词库引入多少个未学习的表达</div>
          </div>
          <Stepper value={st.daily_new} onChange={(v) => void save({ ...st, daily_new: v })} min={0} max={200} step={1} ariaLabel="每日新词" />
        </div>
        <div className="settings-row">
          <div>
            <div className="settings-title">每日复习上限</div>
            <div className="desc">0 表示不限制；超出部分顺延到明天</div>
          </div>
          <Stepper value={st.daily_review} onChange={(v) => void save({ ...st, daily_review: v })} min={0} max={1000} step={10} ariaLabel="每日复习上限" />
        </div>
      </section>

      <section className="card">
        <div className="card-head">
          <h2>记忆算法</h2>
          <span className="muted small">SM-2 改良 · {saving ? '保存中…' : '自动保存'}</span>
        </div>
        {schedFields.map((f) => (
          <div className="settings-row" key={f.key}>
            <div>
              <div className="settings-title">{f.label}</div>
              <div className="desc">{f.desc}</div>
            </div>
            <Stepper
              value={st.sched[f.key]}
              onChange={(v) => setSched(f.key, v)}
              ariaLabel={f.label}
              min={f.key === 'min_ease' ? 1.1 : 0.1}
              max={f.key === 'max_ease' ? 5 : 10000}
              step={f.step}
            />
          </div>
        ))}
        <div className="settings-row">
          <div>
            <div className="settings-title">恢复默认</div>
            <div className="desc">把所有算法参数重置为推荐值</div>
          </div>
          <button
            className="btn"
            type="button"
            onClick={() =>
              void save({
                ...st,
                sched: { default_ease: 2.5, min_ease: 1.3, max_ease: 3, first_interval: 1, second_factor: 2, fuzzy_factor: 0.5, max_interval: 365, relearn_steps: 2 },
              })
            }
          >
            恢复
          </button>
        </div>
      </section>

      {prefs && <PrefsCard prefs={prefs} saved={prefsSaved} onChange={setPrefs} onSave={() => void savePrefs()} onReset={() => prefsSaved && setPrefs(prefsSaved)} saving={saving} noteDraft={noteDraft} setNoteDraft={setNoteDraft} />}

      <section className="card">
        <div className="card-head">
          <h2>手动添加</h2>
          <span className="muted small">通常由 AI skill 自动写入</span>
        </div>
        <div className="form-row">
          <div className="field">
            <label>表达</label>
            <input className="input" value={manual.expression} onChange={(e) => setManual({ ...manual, expression: e.target.value })} placeholder="take ... into account" />
          </div>
          <div className="field">
            <label>类型</label>
            <Segmented<ItemType>
              value={manual.type}
              onChange={(v) => setManual({ ...manual, type: v })}
              options={[
                { value: 'word', label: '单词' },
                { value: 'phrase', label: '搭配' },
                { value: 'pattern', label: '句式' },
              ]}
            />
          </div>
        </div>
        <div className="form-row">
          <div className="field">
            <label>释义</label>
            <input className="input" value={manual.meaning} onChange={(e) => setManual({ ...manual, meaning: e.target.value })} placeholder="v. 考虑到，顾及" />
          </div>
          <div className="field">
            <label>音标 / 标签</label>
            <div className="hstack">
              <input className="input" value={manual.ipa} onChange={(e) => setManual({ ...manual, ipa: e.target.value })} placeholder="/teɪk/" />
              <input className="input" value={manual.tags} onChange={(e) => setManual({ ...manual, tags: e.target.value })} placeholder="写作" />
            </div>
          </div>
        </div>
        <div className="field">
          <label>笔记</label>
          <input className="input" value={manual.note} onChange={(e) => setManual({ ...manual, note: e.target.value })} />
        </div>
        <div className="field">
          <label>例句</label>
          <input className="input" value={manual.sentence} onChange={(e) => setManual({ ...manual, sentence: e.target.value })} placeholder="We should take the cost into account." />
        </div>
        <div className="field">
          <label>译文</label>
          <input className="input" value={manual.translation} onChange={(e) => setManual({ ...manual, translation: e.target.value })} />
        </div>
        <div className="hstack">
          <TypeBadge type={manual.type} />
          <span className="spacer" />
          <button className="btn btn-primary" onClick={() => void addManual()} disabled={!manual.expression.trim()} type="button">
            <Icon name="plus" size={16} /> 添加
          </button>
        </div>
      </section>

      <section className="card">
        <div className="card-head">
          <h2>数据</h2>
        </div>
        <div className="kv-list">
          <div className="kv">
            <span>数据目录</span>
            <code>{dataDir}</code>
          </div>
          <div className="kv">
            <span>数据库</span>
            <code>{db}</code>
          </div>
          <div className="kv">
            <span>账户</span>
            <span>
              {me ? `已登录为 ${me}` : ''}
              <button
                className="btn btn-sm"
                type="button"
                style={{ marginLeft: 10 }}
                onClick={() => {
                  api.logout().finally(() => window.dispatchEvent(new Event(UNAUTHORIZED_EVENT)))
                }}
              >
                退出登录
              </button>
            </span>
          </div>
        </div>
        <div className="hstack wrap" style={{ marginTop: 16 }}>
          <button className="btn" onClick={() => downloadUrl(exportUrl('json'))} type="button">
            <Icon name="download" size={16} /> 导出 JSON（含进度）
          </button>
          <button className="btn" onClick={() => downloadUrl(exportUrl('csv'))} type="button">
            <Icon name="download" size={16} /> 导出 CSV
          </button>
          <button className="btn" onClick={() => fileRef.current?.click()} type="button">
            <Icon name="upload" size={16} /> 导入 JSON
          </button>
          <input
            ref={fileRef}
            type="file"
            accept="application/json,.json"
            hidden
            onChange={(e) => {
              const f = e.target.files?.[0]
              if (f) void onImport(f)
              e.target.value = ''
            }}
          />
        </div>
        <p className="muted small" style={{ marginTop: 12 }}>
          数据库是一个 SQLite 文件，可以直接复制备份；导入按「语言 + 表达」去重，已有词条只补充例句。
        </p>
      </section>

      <section className="card">
        <div className="card-head">
          <h2>快捷键</h2>
        </div>
        <div className="kv-list">
          {[
            [['空格'], '显示释义'],
            [['1'], '不认识'],
            [['2'], '模糊'],
            [['3'], '认识'],
            [['M'], '标记已掌握'],
            [['⌘', 'Z'], '撤销上一次评价'],
            [['Esc'], '退出学习 / 关闭弹窗'],
          ].map(([keys, desc]) => (
            <div className="kv" key={desc as string}>
              <span>{desc as string}</span>
              <Keys keys={keys as string[]} />
            </div>
          ))}
        </div>
      </section>

      <section className="card">
        <div className="settings-row">
          <div>
            <div className="settings-title">朗读失败时提示</div>
            <div className="desc">没有可用语音、网络语音连不上时弹出提示；关闭后朗读失败不再提示（提示里也可以选"这次学习不再提示"）</div>
          </div>
          <Toggle
            on={speakNotice}
            onChange={(v) => {
              setSpeakNotice(v)
              setSpeakNoticePref(v)
            }}
            label="朗读失败时提示"
          />
        </div>
      </section>
    </>
  )
}

const FOCUS_OPTIONS: { value: ItemType; label: string }[] = [
  { value: 'phrase', label: '搭配' },
  { value: 'pattern', label: '句式' },
  { value: 'word', label: '单词' },
]

function PrefsCard({
  prefs,
  saved,
  onChange,
  onSave,
  onReset,
  saving,
  noteDraft,
  setNoteDraft,
}: {
  prefs: Preferences
  saved: Preferences | null
  onChange: (p: Preferences) => void
  onSave: () => void
  onReset: () => void
  saving: boolean
  noteDraft: string
  setNoteDraft: (s: string) => void
}) {
  const dirty = JSON.stringify(prefs) !== JSON.stringify(saved)
  const toggleFocus = (v: string) => {
    const has = prefs.focus.includes(v)
    onChange({ ...prefs, focus: has ? prefs.focus.filter((x) => x !== v) : [...prefs.focus, v] })
  }
  const addNote = () => {
    const t = noteDraft.trim()
    if (!t) return
    onChange({ ...prefs, notes: [...prefs.notes, { at: new Date().toISOString(), text: t }] })
    setNoteDraft('')
  }
  return (
    <section className="card">
      <div className="card-head">
        <h2>AI 学到的偏好</h2>
        <span className="muted small">{dirty ? '有未保存的修改' : prefs.updated_at ? `更新于 ${fmtTime(prefs.updated_at)}` : '全部为默认值'}</span>
      </div>
      <p className="muted small" style={{ marginTop: -8, marginBottom: 8 }}>
        这些偏好在对话中逐步形成：你说"太简单了""多记搭配""我在准备雅思"，AI 就会写进这里，并据此决定翻译时自动提取什么。你也可以直接改。
      </p>
      <div className="settings-row">
        <div>
          <div className="settings-title">翻译后自动记录</div>
          <div className="desc">关闭后只在你明确要求时记录</div>
        </div>
        <Toggle on={prefs.auto_record} onChange={(v) => onChange({ ...prefs, auto_record: v })} label="自动记录" />
      </div>
      <div className="form-row" style={{ marginTop: 14 }}>
        <div className="field">
          <label>难度门槛</label>
          <input className="input" value={prefs.difficulty} onChange={(e) => onChange({ ...prefs, difficulty: e.target.value })} placeholder="B2 / 考研 / 雅思 7" />
        </div>
        <div className="field">
          <label>学习目标</label>
          <input className="input" value={prefs.goal} onChange={(e) => onChange({ ...prefs, goal: e.target.value })} placeholder="雅思 7 分；读懂经济学人" />
        </div>
      </div>
      <div className="settings-row">
        <div>
          <div className="settings-title">每句最多记录</div>
          <div className="desc">一句原文里最多提取几条表达</div>
        </div>
        <Stepper value={prefs.max_per_sentence} onChange={(v) => onChange({ ...prefs, max_per_sentence: v })} max={Infinity} ariaLabel="每句最多记录" />
      </div>
      <div className="field" style={{ marginTop: 14 }}>
        <label>重点类型（数字为优先级）</label>
        <div className="hstack wrap">
          {FOCUS_OPTIONS.map((o) => {
            const idx = prefs.focus.indexOf(o.value)
            return (
              <button key={o.value} type="button" className={`chip${idx >= 0 ? ' on' : ''}`} onClick={() => toggleFocus(o.value)}>
                {idx >= 0 && <span className="chip-n">{idx + 1}</span>}
                {o.label}
              </button>
            )
          })}
        </div>
      </div>
      <div className="form-row">
        <div className="field">
          <label>感兴趣的话题</label>
          <TagEditor tags={prefs.topics} onChange={(topics) => onChange({ ...prefs, topics })} placeholder="商业、心理、技术…" />
        </div>
        <div className="field">
          <label>不记录</label>
          <TagEditor tags={prefs.avoid} onChange={(avoid) => onChange({ ...prefs, avoid })} placeholder="基础词、专有名词…" />
        </div>
      </div>
      <div className="field">
        <label>备注（对话中的原话或概括）</label>
        {prefs.notes.length > 0 && (
          <ul className="notes">
            {prefs.notes.map((n, i) => (
              <li key={`${n.at}-${i}`}>
                <span className="notes-at">{n.at}</span>
                <span className="notes-text">{n.text}</span>
                <button type="button" className="icon-btn plain notes-x" aria-label="删除" onClick={() => onChange({ ...prefs, notes: prefs.notes.filter((_, j) => j !== i) })}>
                  <Icon name="xmark" size={14} />
                </button>
              </li>
            ))}
          </ul>
        )}
        <div className="hstack">
          <input
            className="input"
            value={noteDraft}
            onChange={(e) => setNoteDraft(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Enter') {
                e.preventDefault()
                addNote()
              }
            }}
            placeholder="添加一条，回车确认"
          />
        </div>
      </div>
      <div className="hstack">
        <button className="btn btn-primary" onClick={onSave} disabled={!dirty || saving} type="button">
          保存偏好
        </button>
        <button className="btn" onClick={onReset} disabled={!dirty} type="button">
          放弃修改
        </button>
      </div>
    </section>
  )
}

function TagEditor({ tags, onChange, placeholder }: { tags: string[]; onChange: (t: string[]) => void; placeholder?: string }) {
  const [draft, setDraft] = useState('')
  const add = () => {
    const parts = draft
      .split(/[,，]/)
      .map((s) => s.trim())
      .filter((s) => s && !tags.includes(s))
    if (parts.length) onChange([...tags, ...parts])
    setDraft('')
  }
  return (
    <div className="tag-editor">
      {tags.map((t) => (
        <span key={t} className="tag">
          {t}
          <button type="button" aria-label={`移除 ${t}`} onClick={() => onChange(tags.filter((x) => x !== t))}>
            ×
          </button>
        </span>
      ))}
      <input
        className="tag-input"
        value={draft}
        onChange={(e) => setDraft(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === 'Enter' || e.key === ',' || e.key === '，') {
            e.preventDefault()
            add()
          }
        }}
        onBlur={add}
        placeholder={tags.length ? '' : placeholder}
      />
    </div>
  )
}
