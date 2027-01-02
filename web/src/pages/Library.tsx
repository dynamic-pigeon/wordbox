import { useEffect, useState } from 'react'
import type { Item, ItemStatus, ItemType } from '../types'
import { Empty, ItemRow, Spinner } from '../components/Bits'
import { Icon } from '../components/Icon'
import { Segmented } from '../components/Controls'
import { ItemSheet } from './ItemSheet'
import { TYPE_OPTIONS } from '../format'
import { useFetch, type Navigate } from '../hooks'

type TypeFilter = 'all' | ItemType
type StatusFilter = 'all' | ItemStatus | 'due'
type SortKey = 'updated' | 'created' | 'due' | 'expression' | 'ease'

const LIMIT = 100

export function Library({ selectedId, navigate }: { selectedId: string; navigate: Navigate }) {
  const [q, setQ] = useState('')
  const [type, setType] = useState<TypeFilter>('all')
  const [status, setStatus] = useState<StatusFilter>('all')
  const [sort, setSort] = useState<SortKey>('updated')

  // "待复习"由服务端按它的学习日筛（status=due），前端不自己判断哪些今天到期
  const params = new URLSearchParams({ limit: String(LIMIT), sort })
  if (q.trim()) params.set('q', q.trim())
  if (type !== 'all') params.set('type', type)
  if (status === 'due') {
    params.set('status', 'due')
    params.set('sort', 'due')
  } else if (status !== 'all') params.set('status', status)
  const url = `/api/items?${params}`

  // 条件变了先停 180ms 再发请求，别每敲一个字符都查一次
  const [debounced, setDebounced] = useState(url)
  useEffect(() => {
    const t = window.setTimeout(() => setDebounced(url), 180)
    return () => window.clearTimeout(t)
  }, [url])
  const { data, error } = useFetch<{ items: Item[]; total: number }>(debounced, { keepPreviousData: true })

  const closeSheet = () => navigate('/library')
  const items = data?.items ?? null
  const total = data?.total ?? 0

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
        <Segmented value={type} onChange={setType} ariaLabel="类型" options={[{ value: 'all', label: '全部' }, ...TYPE_OPTIONS]} />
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

      {error ? (
        <div className="card">
          <Empty title="无法加载" desc={error} />
        </div>
      ) : items === null ? (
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
