import { useState } from 'react'

export function Segmented<T extends string>({
  value,
  options,
  onChange,
  ariaLabel,
}: {
  value: T
  options: { value: T; label: string }[]
  onChange: (v: T) => void
  ariaLabel?: string
}) {
  // 一组单选按钮（筛选器、类型选择）：用 aria-pressed 表示选中，不用 tablist（那套语义要求配 tabpanel）
  return (
    <div className="segmented" role="group" aria-label={ariaLabel}>
      {options.map((o) => (
        <button key={o.value} type="button" aria-pressed={o.value === value} className={o.value === value ? 'active' : ''} onClick={() => onChange(o.value)}>
          {o.label}
        </button>
      ))}
    </div>
  )
}

export function Toggle({ on, onChange, label }: { on: boolean; onChange: (v: boolean) => void; label?: string }) {
  return (
    <button type="button" role="switch" aria-checked={on} aria-label={label} className={`toggle${on ? ' on' : ''}`} onClick={() => onChange(!on)} />
  )
}

/** 数值步进器：中间是可直接输入的数字框，两侧 ± 按钮；回车 / 失焦提交，↑↓ 也能调 */
export function Stepper({
  value,
  onChange,
  min = 0,
  max = 1000,
  step = 1,
  digits,
  unit,
  ariaLabel,
}: {
  value: number
  onChange: (v: number) => void
  min?: number
  max?: number
  step?: number
  digits?: number // 小数位数，默认按 step 推断
  unit?: string
  ariaLabel?: string
}) {
  const [draft, setDraft] = useState<string | null>(null)
  const dp = digits ?? Math.max(0, (String(step).split('.')[1] ?? '').length)
  const clamp = (v: number) => {
    const c = Math.min(max, Math.max(min, v))
    return Number(c.toFixed(dp))
  }
  const commit = (text: string | null) => {
    setDraft(null)
    if (text === null) return
    const n = parseFloat(text.replace(/,/g, ''))
    if (Number.isNaN(n)) return // 非法输入：放弃
    const next = clamp(n)
    if (next !== value) onChange(next)
  }
  const change = (delta: number) => {
    setDraft(null)
    const next = clamp(value + delta)
    if (next !== value) onChange(next)
  }
  const shown = draft ?? String(value)
  return (
    <div className="stepper" aria-label={ariaLabel}>
      <button type="button" onClick={() => change(-step)} disabled={value <= min} aria-label="减少">
        −
      </button>
      <input
        className="stepper-input"
        type="text"
        inputMode="decimal"
        value={shown}
        aria-label={ariaLabel ?? '数值'}
        onChange={(e) => setDraft(e.target.value)}
        onFocus={(e) => e.currentTarget.select()}
        onBlur={() => commit(draft)}
        onKeyDown={(e) => {
          if (e.key === 'Enter') {
            commit(draft)
            e.currentTarget.blur()
          } else if (e.key === 'ArrowUp') {
            e.preventDefault()
            change(step)
          } else if (e.key === 'ArrowDown') {
            e.preventDefault()
            change(-step)
          } else if (e.key === 'Escape') {
            setDraft(null)
            e.currentTarget.blur()
          }
        }}
      />
      <button type="button" onClick={() => change(step)} disabled={value >= max} aria-label="增加">
        +
      </button>
      {unit && <span className="stepper-unit">{unit}</span>}
    </div>
  )
}
