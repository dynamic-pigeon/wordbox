import { useEffect, useState } from 'react'
import { api } from '../api'
import type { Stats as StatsT } from '../types'
import { pct, TYPE_LABEL } from '../utils'
import { Empty, ItemRow, Spinner, Tile } from '../components/Bits'
import { ForecastChart, StackedBars } from '../components/Charts'
import { Heatmap } from '../components/Heatmap'

export function Stats({ navigate }: { navigate: (p: string) => void }) {
  const [s, setS] = useState<StatsT | null>(null)
  const [err, setErr] = useState('')

  useEffect(() => {
    api
      .get<StatsT>('/api/stats')
      .then(setS)
      .catch((e: Error) => setErr(e.message))
  }, [])

  if (err) return <Empty title="无法加载" desc={err} />
  if (!s) return <Spinner />
  const d = s.dashboard
  const g30 = s.grades_30 ?? {}
  const g30Total = (g30.know ?? 0) + (g30.fuzzy ?? 0) + (g30.unknown ?? 0)
  const types = (['word', 'phrase', 'pattern'] as const).map((t) => ({ key: t, n: s.by_type?.[t] ?? 0 }))
  const totalTypes = Math.max(1, types.reduce((a, b) => a + b.n, 0))

  return (
    <>
      <header className="page-head">
        <h1 className="title">统计</h1>
        <p className="muted">词库规模、记忆质量与复习节奏</p>
      </header>

      <section className="tiles">
        <Tile label="词条总数" value={d.total} sub={`学习中 ${d.learning} · 已掌握 ${d.mastered}`} />
        <Tile label="成熟词条" value={s.mature} sub="间隔 ≥ 21 天" accent />
        <Tile label="近 30 天正确率" value={pct(s.retention_30)} sub={`${s.total_reviews} 次复习`} />
        <Tile label="平均 EF" value={s.avg_ease.toFixed(2)} sub="难度因子，越高越容易" />
      </section>

      <section className="card">
        <div className="card-head">
          <h2>最近 28 天</h2>
          <span className="muted small">三档评价</span>
        </div>
        <StackedBars data={s.daily_grades ?? []} />
        <div className="legend">
          <span>
            <i className="dot-know" />
            认识 {g30.know ?? 0}
          </span>
          <span>
            <i className="dot-fuzzy" />
            模糊 {g30.fuzzy ?? 0}
          </span>
          <span>
            <i className="dot-unknown" />
            不认识 {g30.unknown ?? 0}
          </span>
          {g30Total > 0 && <span className="muted">近 30 天共 {g30Total} 次</span>}
        </div>
      </section>

      <section className="grid-2">
        <div className="card">
          <div className="card-head">
            <h2>构成</h2>
          </div>
          <div className="bar-stack">
            {types.map((t) => (
              <div key={t.key} style={{ width: `${(t.n / totalTypes) * 100}%`, background: `var(--${t.key === 'word' ? 'blue' : t.key === 'phrase' ? 'green' : 'purple'})` }} />
            ))}
          </div>
          <div className="legend">
            {types.map((t) => (
              <span key={t.key}>
                <i className={`dot-${t.key}`} />
                {TYPE_LABEL[t.key]} {t.n}
              </span>
            ))}
          </div>
          <div className="kv-list" style={{ marginTop: 16 }}>
            <div className="kv">
              <span>未学习</span>
              <span>{s.by_status?.new ?? 0}</span>
            </div>
            <div className="kv">
              <span>学习中（年轻 / 成熟）</span>
              <span>
                {s.young} / {s.mature}
              </span>
            </div>
            <div className="kv">
              <span>已掌握</span>
              <span>{s.by_status?.mastered ?? 0}</span>
            </div>
            <div className="kv">
              <span>连续打卡</span>
              <span>{d.streak} 天</span>
            </div>
          </div>
        </div>
        <div className="card">
          <div className="card-head">
            <h2>难度分布</h2>
            <span className="muted small">按 EF</span>
          </div>
          <EaseHistogram data={s.ease_histogram ?? []} />
          <div className="card-head" style={{ marginTop: 20 }}>
            <h2>间隔分布</h2>
          </div>
          <IntervalHistogram data={s.interval_histogram ?? []} />
        </div>
      </section>

      <section className="card">
        <div className="card-head">
          <h2>未来 30 天</h2>
        </div>
        <ForecastChart data={d.forecast} highlightToday={d.today} />
      </section>

      <section className="card">
        <div className="card-head">
          <h2>最近 12 周</h2>
        </div>
        <Heatmap data={d.daily} />
      </section>

      {s.top_lapses && s.top_lapses.length > 0 && (
        <section className="card card-flush">
          <div className="card-head" style={{ padding: '4px 4px 8px' }}>
            <h2>最常忘记</h2>
          </div>
          <ul className="list">
            {s.top_lapses.map((it) => (
              <li key={it.id}>
                <ItemRow item={it} onClick={() => navigate(`/library/${it.id}`)} />
              </li>
            ))}
          </ul>
        </section>
      )}
    </>
  )
}

function EaseHistogram({ data }: { data: number[] }) {
  const labels = ['< 1.6', '1.6–2.0', '2.0–2.4', '2.4–2.8', '≥ 2.8']
  const max = Math.max(1, ...data)
  return (
    <div className="hist">
      {labels.map((l, i) => (
        <div key={l} className="hist-row">
          <span className="hist-label">{l}</span>
          <div className="hist-bar">
            <div style={{ width: `${((data[i] ?? 0) / max) * 100}%` }} />
          </div>
          <span className="hist-n">{data[i] ?? 0}</span>
        </div>
      ))}
    </div>
  )
}

function IntervalHistogram({ data }: { data: number[] }) {
  const labels = ['1–7 天', '8–30 天', '31–90 天', '91–365 天', '> 1 年']
  const max = Math.max(1, ...data)
  return (
    <div className="hist">
      {labels.map((l, i) => (
        <div key={l} className="hist-row">
          <span className="hist-label">{l}</span>
          <div className="hist-bar">
            <div style={{ width: `${((data[i] ?? 0) / max) * 100}%` }} />
          </div>
          <span className="hist-n">{data[i] ?? 0}</span>
        </div>
      ))}
    </div>
  )
}
