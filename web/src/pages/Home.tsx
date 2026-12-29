import { useEffect, useState } from 'react'
import { api } from '../api'
import type { Dashboard, Item } from '../types'
import { fmtDateCN, pct } from '../utils'
import { Empty, ItemRow, Spinner, Tile } from '../components/Bits'
import { ForecastChart } from '../components/Charts'
import { Heatmap } from '../components/Heatmap'
import { Icon } from '../components/Icon'
import { ProgressRing } from '../components/ProgressRing'

export function Home({ navigate }: { navigate: (p: string) => void }) {
  const [data, setData] = useState<{ dashboard: Dashboard; latest: Item[] | null } | null>(null)
  const [err, setErr] = useState('')

  useEffect(() => {
    api
      .get<{ dashboard: Dashboard; latest: Item[] }>('/api/dashboard')
      .then(setData)
      .catch((e: Error) => setErr(e.message))
  }, [])

  if (err) return <Empty title="无法加载" desc={err} />
  if (!data) return <Spinner />
  const d = data.dashboard
  const total = d.done_today + d.queue
  const hour = new Date().getHours()
  const greet = hour < 6 ? '夜深了' : hour < 12 ? '早上好' : hour < 18 ? '下午好' : '晚上好'
  const headline =
    d.total === 0
      ? '从一句话开始积累'
      : d.queue === 0
        ? d.done_today > 0
          ? '今天的任务完成了'
          : '今天没有待复习'
        : d.done_today > 0
          ? `还剩 ${d.queue} 个，继续`
          : `今天有 ${d.queue} 个要学`
  const cappedOut = d.queue === 0 && d.daily_total > 0 && d.left_today === 0 && (d.new > 0 || d.due_today > 0)
  const lede = cappedOut
    ? `今天已达到总量上限 ${d.daily_total} 个，剩下的明天继续。`
    : d.total === 0
      ? '把句子交给 AI 翻译，它会自动把值得学的单词、搭配、句式收进这里，按遗忘曲线安排复习。'
      : d.streak > 0
        ? `已连续打卡 ${d.streak} 天，近 7 天正确率 ${pct(d.retention_7)}。`
        : '每天几分钟，让记忆留在长期记忆里。'
  const latest = data.latest ?? []

  return (
    <>
      <section className="hero">
        <div className="hero-text">
          <p className="eyebrow">
            {greet} · {fmtDateCN(d.today)}
          </p>
          <h1 className="headline">{headline}</h1>
          <p className="lede">{lede}</p>
          <div className="hero-actions">
            <button className="btn btn-primary btn-lg" onClick={() => navigate('/study')} disabled={d.queue === 0} type="button">
              <Icon name="play" size={18} />
              {d.done_today > 0 ? '继续学习' : '开始学习'}
            </button>
            <button className="btn btn-link" onClick={() => navigate('/library')} type="button">
              浏览词库 <Icon name="chevron-right" size={16} />
            </button>
          </div>
        </div>
        <div className="hero-ring">
          <ProgressRing value={d.done_today} max={total}>
            <div className="ring-num">{d.done_today}</div>
            <div className="ring-sub">
              今日 {total}
              {d.daily_total > 0 ? ` · 上限 ${d.daily_total}` : ''}
            </div>
          </ProgressRing>
          {total > 0 && d.queue === 0 && (
            <div className="ring-done">
              <Icon name="check" size={16} /> 全部完成
            </div>
          )}
        </div>
      </section>

      <section className="tiles">
        <Tile label="待复习" value={d.due_today} sub="今天到期" accent={d.due_today > 0} />
        <Tile label="新词" value={d.new_today} sub={`还有 ${d.new} 个未学`} />
        <Tile label="连续打卡" value={d.streak} unit="天" sub={d.reviewed_today ? '今天已完成' : '今天还没复习'} />
        <Tile label="正确率" value={pct(d.retention_7)} sub="近 7 天" />
      </section>

      <section className="grid-2">
        <div className="card">
          <div className="card-head">
            <h2>未来 30 天</h2>
            <span className="muted small">预计到期</span>
          </div>
          <ForecastChart data={d.forecast} highlightToday={d.today} />
        </div>
        <div className="card">
          <div className="card-head">
            <h2>最近 12 周</h2>
            <span className="muted small">{d.daily.filter((x) => x.count > 0).length} 天有复习</span>
          </div>
          <Heatmap data={d.daily} />
        </div>
      </section>

      <section className="card">
        <div className="card-head">
          <h2>最近收录</h2>
          <button className="btn btn-link" onClick={() => navigate('/library')} type="button">
            查看全部 <Icon name="chevron-right" size={16} />
          </button>
        </div>
        {latest.length === 0 ? (
          <Empty
            title="词库还是空的"
            desc="在 pi 里让 AI 翻译一句英文，它会自动记录值得学的表达。"
            action={
              <button className="btn" onClick={() => navigate('/settings')} type="button">
                查看 AI skill 的安装方式
              </button>
            }
          />
        ) : (
          <ul className="list">
            {latest.map((it) => (
              <li key={it.id}>
                <ItemRow item={it} onClick={() => navigate(`/library/${it.id}`)} />
              </li>
            ))}
          </ul>
        )}
      </section>
    </>
  )
}
