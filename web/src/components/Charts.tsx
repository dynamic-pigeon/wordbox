import { useId, useState } from 'react'
import type { DayCount } from '../types'
import { fmtDayShort } from '../format'
import { retention } from '../memory'

/** SVG 里的 id 是整个页面唯一的，按实例生成，多个图表同时出现也不冲突 */
function useSvgId() {
  return useId().replace(/[^a-zA-Z0-9]/g, '')
}

/** 未来 30 天复习量柱状图（Apple 风格：细柱、淡色、今日高亮） */
export function ForecastChart({ data, highlightToday }: { data: DayCount[]; highlightToday?: string }) {
  const [hover, setHover] = useState<number | null>(null)
  if (!data.length) return null
  const W = 640
  const H = 200
  const padL = 30
  const padR = 8
  const padT = 10
  const padB = 26
  const innerW = W - padL - padR
  const innerH = H - padT - padB
  const bw = innerW / data.length
  const max = niceMax(Math.max(1, ...data.map((d) => d.count)))
  const ticks = data.map((_, i) => i).filter((i) => i % 5 === 0)
  const tipW = 124
  const tipX = hover !== null ? Math.min(W - tipW - 4, Math.max(4, padL + hover * bw + bw / 2 - tipW / 2)) : 0
  return (
    <svg className="chart" viewBox={`0 0 ${W} ${H}`} role="img" aria-label="未来 30 天复习量" onMouseLeave={() => setHover(null)}>
      {[0, 0.5, 1].map((f) => {
        const y = padT + innerH * (1 - f)
        return <line key={f} x1={padL} x2={W - padR} y1={y} y2={y} className="chart-grid" />
      })}
      {[0, 0.5, 1].map((f) => (
        <text key={f} x={padL - 8} y={padT + innerH * (1 - f) + 4} className="chart-tick" textAnchor="end">
          {Number.isInteger(max * f) ? max * f : (max * f).toFixed(1)}
        </text>
      ))}
      {data.map((d, i) => {
        const h = (d.count / max) * innerH
        const x = padL + i * bw
        const y = padT + innerH - h
        const isToday = d.date === highlightToday
        return (
          <g key={d.date} onMouseEnter={() => setHover(i)}>
            <rect x={x} y={padT} width={bw} height={innerH} fill="transparent" />
            <rect
              className={`chart-bar${isToday ? ' today' : ''}${hover === i ? ' hover' : ''}`}
              x={x + bw * 0.2}
              y={d.count > 0 ? y : padT + innerH - 2}
              width={bw * 0.6}
              height={Math.max(2, h)}
              rx={Math.min(5, bw * 0.3)}
            />
          </g>
        )
      })}
      {ticks.map((i) => (
        <text key={i} x={padL + i * bw + bw / 2} y={H - 8} className="chart-tick" textAnchor="middle">
          {fmtDayShort(data[i].date)}
        </text>
      ))}
      {hover !== null && data[hover] && (
        <g pointerEvents="none">
          <rect className="chart-tip" x={tipX} y={padT} width={tipW} height={34} rx={10} />
          <text className="chart-tip-text" x={tipX + tipW / 2} y={padT + 21} textAnchor="middle">
            {fmtDayShort(data[hover].date)} · {data[hover].count} 个
          </text>
        </g>
      )}
    </svg>
  )
}

/** 取一个"好看"的坐标上限：1, 2, 5, 10, 20, 50 ... */
function niceMax(v: number): number {
  const candidates = [2, 5, 10, 20, 50, 100, 200, 500, 1000, 2000, 5000]
  return candidates.find((c) => c >= v) ?? v
}

/** 一组堆叠柱（最近 28 天的三档评价） */
export function StackedBars({ data, height = 140 }: { data: { know: number; fuzzy: number; unknown: number }[]; height?: number }) {
  const W = 640
  const padT = 10
  const padB = 20
  const innerH = height - padT - padB
  const bw = W / Math.max(1, data.length)
  const max = Math.max(1, ...data.map((d) => d.know + d.fuzzy + d.unknown))
  return (
    <svg className="chart" viewBox={`0 0 ${W} ${height}`} role="img" aria-label="最近 28 天复习">
      {data.map((d, i) => {
        const ks = (d.know / max) * innerH
        const fs = (d.fuzzy / max) * innerH
        const us = (d.unknown / max) * innerH
        const x = i * bw + bw * 0.2
        const w = bw * 0.6
        const base = padT + innerH
        return (
          <g key={i}>
            {us > 0 && <rect x={x} y={base - us} width={w} height={us} fill="var(--red)" rx={2} />}
            {fs > 0 && <rect x={x} y={base - us - fs} width={w} height={fs} fill="var(--orange)" />}
            {ks > 0 && <rect x={x} y={base - us - fs - ks} width={w} height={ks} fill="var(--green)" rx={2} />}
          </g>
        )
      })}
    </svg>
  )
}

/** 单个词条的遗忘曲线 */
export function RetentionCurve({ interval, width = 320, height = 120 }: { interval: number; width?: number; height?: number }) {
  const fillId = useSvgId()
  const days = Math.max(30, Math.ceil(interval * 1.6))
  const pts: string[] = []
  for (let t = 0; t <= days; t += 1) {
    const r = retention(interval, t)
    const x = (t / days) * (width - 8) + 4
    const y = 8 + (1 - r) * (height - 28)
    pts.push(`${t === 0 ? 'M' : 'L'}${x.toFixed(1)} ${y.toFixed(1)}`)
  }
  const d = pts.join(' ')
  const dueX = 4 + (Math.min(interval || days, days) / days) * (width - 8)
  return (
    <svg className="chart" viewBox={`0 0 ${width} ${height}`} role="img" aria-label="遗忘曲线">
      <defs>
        <linearGradient id={fillId} x1="0" y1="0" x2="0" y2="1">
          <stop offset="0%" style={{ stopColor: 'var(--blue)', stopOpacity: 0.35 }} />
          <stop offset="100%" style={{ stopColor: 'var(--blue)', stopOpacity: 0 }} />
        </linearGradient>
      </defs>
      <path d={`${d} L${width - 4} ${height - 20} L4 ${height - 20} Z`} fill={`url(#${fillId})`} />
      <path d={d} fill="none" stroke="var(--blue)" strokeWidth={2} strokeLinejoin="round" />
      {interval > 0 && (
        <>
          <line x1={dueX} x2={dueX} y1={8} y2={height - 20} stroke="var(--text-3)" strokeDasharray="3 3" />
          <text x={dueX} y={height - 6} className="chart-tick" textAnchor="middle">
            复习日 · 第 {interval} 天
          </text>
        </>
      )}
      {!(interval > 0 && dueX < 70) && (
        <text x={4} y={height - 6} className="chart-tick">
          今天
        </text>
      )}
    </svg>
  )
}
