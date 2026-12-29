import { useEffect, useRef, useState } from 'react'
import { api } from '../api'
import type { Item, ItemStatus, ItemType } from '../types'
import { Empty, ItemRow, Spinner } from '../components/Bits'
import { Icon } from '../components/Icon'
import { Segmented } from '../components/Controls'
import { ItemSheet } from './ItemSheet'

type TypeFilter = 'all' | ItemType
type StatusFilter = 'all' | ItemStatus | 'due'
type SortKey = 'updated' | 'created' | 'due' | 'expression' | 'ease'

export function Library({ selectedId, navigate }: { selectedId: string; navigate: (p: string) => void }) {
  const [q, setQ] = useState('')
  const [type, setType] = useState<TypeFilter>('all')
  const [status, setStatus] = useState<StatusFilter>('all')
  const [sort, setSort] = useState<SortKey>('updated')
  const [items, setItems] = useState<Item[] | null>(null)
  const [total, setTotal] = useState(0)
  const [limit] = useState(100)
  const debounce = useRef<number | undefined>(undefined)

  useEffect(() => {
    window.clearTimeout(debounce.current)
    debounce.current = window.setTimeout(() => {
      const params = new URLSearchParams({ limit: String(limit), sort })
      if (q.trim()) params.set('q', q.trim())
      if (type !== 'all') params.set('type', type)
      if (status === 'due') params.set('status', 'learning')
      else if (status !== 'all') params.set('status', status)
      if (status === 'due') params.set('sort', 'due')
      api
        .get<{ items: Item[]; total: number }>(`/api/items?${params}`)
        .then((r) => {
          let list = r.items
          if (status === 'due') {
            const today = new Date().toISOString().slice(0, 10)
            list = list.filter((it) => it.status === 'learning' && it.due !== undefined && it.due <= today)
          }
          setItems(list)
          setTotal(status === 'due' ? list.length : r.total)
        })
        .catch(() => {
          setItems([])
          setTotal(0)
        })
    }, 180)
    return () => window.clearTimeout(debounce.current)
  }, [q, type, status, sort, limit])

  const closeSheet = () => navigate('/library')

  return (
    <>
      <header className="page-head">
        <h1 className="title">词库</h1>
        <p className="muted">{total} 个表达</p>
      </header>

      <div className="toolbar">
        <div className="search">
          <Icon name="search" size={18} />
          <input className="input" placeholder="搜索单词、释义、标签" value={q} onChange={(e) => setQ(e.target.value)} aria-label="搜索" />
        </div>
        <Segmented
          value={type}
          onChange={setType}
          ariaLabel="类型"
          options={[
            { value: 'all', label: '全部' },
            { value: 'word', label: '单词' },
            { value: 'phrase', label: '搭配' },
            { value: 'pattern', label: '句式' },
          ]}
        />
      </div>
      <div className="toolbar">
        <Segmented
          value={status}
          onChange={setStatus}
          ariaLabel="状态"
          options={[
            { value: 'all', label: '全部' },
            { value: 'due', label: '待复习' },
            { value: 'learning', label: '学习中' },
            { value: 'new', label: '未学习' },
            { value: 'mastered', label: '已掌握' },
          ]}
        />
        <span className="spacer" />
        <label className="muted small hstack">
          排序
          <select className="input select" value={sort} onChange={(e) => setSort(e.target.value as SortKey)} aria-label="排序">
            <option value="updated">最近更新</option>
            <option value="created">最近收录</option>
            <option value="due">最早到期</option>
            <option value="expression">字母顺序</option>
            <option value="ease">最难（低 EF）</option>
          </select>
        </label>
      </div>

      {items === null ? (
        <Spinner />
      ) : items.length === 0 ? (
        <div className="card">
          <Empty title="没有匹配的词条" desc={q ? `没有找到包含「${q}」的表达。` : '换个筛选条件试试。'} />
        </div>
      ) : (
        <div className="card card-flush">
          <ul className="list">
            {items.map((it) => (
              <li key={it.id}>
                <ItemRow item={it} onClick={() => navigate(`/library/${it.id}`)} />
              </li>
            ))}
          </ul>
          {total > items.length && (
            <div className="muted small" style={{ textAlign: 'center', padding: '12px 0 4px' }}>
              仅显示前 {items.length} 条，共 {total} 条
            </div>
          )}
        </div>
      )}

      {selectedId && <ItemSheet id={Number(selectedId)} onClose={closeSheet} navigate={navigate} />}
    </>
  )
}
