import type { ReactNode } from 'react'
import type { Item, ItemType } from '../types'
import { TYPE_LABEL, dueLabel, dueTone } from '../format'
import { speak } from '../speech'
import { splitHighlight } from '../highlight'
import { useToday } from '../hooks'
import { Icon } from './Icon'

export function Tile({ label, value, unit, sub, accent }: { label: string; value: number | string; unit?: string; sub?: string; accent?: boolean }) {
  return (
    <div className={`tile${accent ? ' accent' : ''}`}>
      <div className="tile-label">{label}</div>
      <div className="tile-value">
        {value}
        {unit && <small>{unit}</small>}
      </div>
      {sub && <div className="tile-sub">{sub}</div>}
    </div>
  )
}

export function Empty({ title, desc, action }: { title: string; desc?: string; action?: ReactNode }) {
  return (
    <div className="empty">
      <h3>{title}</h3>
      {desc && <p>{desc}</p>}
      {action}
    </div>
  )
}

export function Spinner() {
  return <div className="spinner" aria-label="加载中" />
}

export function TypeBadge({ type }: { type: ItemType }) {
  return <span className={`badge ${type}`}>{TYPE_LABEL[type]}</span>
}

/** 列表中的一行 */
export function ItemRow({ item, onClick }: { item: Item; onClick?: () => void }) {
  const today = useToday()
  const tone = dueTone(item.due, item.status, today)
  return (
    <button className="row" onClick={onClick} type="button">
      <div className="row-main">
        <span className="row-expr">{item.expression}</span>
        <TypeBadge type={item.type} />
        {tone && <span className={`badge ${tone}`}>{dueLabel(item.due, item.status, today)}</span>}
      </div>
      {item.meaning && <div className="row-meaning">{item.meaning}</div>}
      <div className="row-meta">
        <span>{item.status === 'learning' ? `间隔 ${item.interval} 天` : item.status === 'new' ? '未开始' : '已掌握'}</span>
        {item.tags && <span>{item.tags}</span>}
      </div>
    </button>
  )
}

/** 高亮表达式的文本 */
export function Highlight({ text, expression, match }: { text: string; expression: string; match?: string | null }) {
  const parts = splitHighlight(text, expression, match)
  if (!parts) return <>{text}</>
  return (
    <>
      {parts[0]}
      <mark>{parts[1]}</mark>
      {parts[2]}
    </>
  )
}

export function SpeakButton({ text, className, size = 18 }: { text: string; className?: string; size?: number }) {
  return (
    <button className={`icon-btn plain${className ? ` ${className}` : ''}`} onClick={() => speak(text)} aria-label="朗读" type="button">
      <Icon name="speaker" size={size} />
    </button>
  )
}

/** 表达 + 音标 + 朗读：学习卡片和词条详情共用。句式里的 ... 读成 blah */
export function ExpressionHead({ expression, type, ipa }: { expression: string; type: ItemType; ipa?: string }) {
  return (
    <>
      <h1 className={`study-expression ${type}`}>{expression}</h1>
      {type === 'word' && ipa && (
        <div className="study-ipa">
          <span>{ipa}</span>
          <SpeakButton text={expression} />
        </div>
      )}
      {type !== 'word' && (
        <div className="study-ipa">
          <SpeakButton text={expression.replace(/\.\.\./g, 'blah')} />
        </div>
      )}
    </>
  )
}

export function Keys({ keys }: { keys: string[] }) {
  return (
    <span className="kbd-group">
      {keys.map((k) => (
        <kbd key={k}>{k}</kbd>
      ))}
    </span>
  )
}
