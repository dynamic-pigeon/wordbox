import { dayStr, parseDay } from '../format'
import type { DayCount } from '../types'

/** 最近 N 周的复习热力图（列 = 周，行 = 周日..周六）。today 是服务端的学习日，用来区分还没到的格子 */
export function Heatmap({ data, today }: { data: DayCount[]; today: string }) {
  if (!data.length) return null
  const start = parseDay(data[0].date)
  start.setDate(start.getDate() - start.getDay())
  const end = parseDay(data[data.length - 1].date)
  const map = new Map(data.map((d) => [d.date, d.count]))
  const cells: { date: string; count: number; future: boolean }[] = []
  for (const d = new Date(start); d <= end; d.setDate(d.getDate() + 1)) {
    const key = dayStr(d)
    cells.push({ date: key, count: map.get(key) ?? 0, future: key > today })
  }
  const weeks = Math.ceil(cells.length / 7)
  const max = Math.max(1, ...cells.map((c) => c.count))
  return (
    <div className="heatmap-wrap">
      <div className="heatmap" style={{ gridTemplateColumns: `repeat(${weeks}, minmax(0, 1fr))`, maxWidth: weeks * 26 }}>
        {cells.map((c) => (
          <div
            key={c.date}
            className={`heat-cell${c.future ? ' future' : ''}`}
            title={`${c.date}：${c.count} 次复习`}
            style={{ opacity: c.future ? 0 : c.count ? 0.25 + 0.75 * (c.count / max) : 0.08 }}
          />
        ))}
      </div>
    </div>
  )
}
