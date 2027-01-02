import { createContext, useCallback, useContext, useEffect, useRef, useState } from 'react'
import { api } from './api'

/** 页面间跳转：改 hash。App 提供给每个页面 */
export type Navigate = (to: string) => void

/** 极简 hash 路由：#/study、#/library/12 */
export function useHashRoute() {
  const [path, setPath] = useState(() => normalize(location.hash))
  useEffect(() => {
    // 只有切换页面才回到顶部；同一页面里打开 / 关闭详情（/library → /library/12）保持滚动位置
    let page = parsePath(normalize(location.hash)).page
    const onChange = () => {
      const p = normalize(location.hash)
      setPath(p)
      const next = parsePath(p).page
      if (next !== page) window.scrollTo({ top: 0 })
      page = next
    }
    window.addEventListener('hashchange', onChange)
    return () => window.removeEventListener('hashchange', onChange)
  }, [])
  const navigate = useCallback<Navigate>((to) => {
    location.hash = to
  }, [])
  return { path, navigate }
}

function normalize(hash: string): string {
  const p = hash.replace(/^#/, '')
  return p.startsWith('/') ? p : `/${p}`
}

export function parsePath(path: string): { page: string; param: string } {
  const m = path.match(/^\/([a-z]+)(?:\/(\d+))?/)
  return { page: m?.[1] ?? 'home', param: m?.[2] ?? '' }
}

/** 跟 localStorage 同步的 state。写盘放在 effect 里：state 的 updater 必须是纯函数 */
export function useLocalStorage<T>(key: string, initial: T): [T, (v: T | ((p: T) => T)) => void] {
  const [value, setValue] = useState<T>(() => {
    try {
      const raw = localStorage.getItem(key)
      return raw ? (JSON.parse(raw) as T) : initial
    } catch {
      return initial
    }
  })
  useEffect(() => {
    try {
      localStorage.setItem(key, JSON.stringify(value))
    } catch {
      /* ignore */
    }
  }, [key, value])
  return [value, setValue]
}

/**
 * 拉取一个 GET 接口：loading / error / data 三态，url 变了就重新拉。
 * keepPreviousData：换 url 时先留着旧数据（列表筛选时不要闪一下 spinner）。
 * reload 成功返回 true；晚到的旧响应会被丢弃。
 */
export function useFetch<T>(url: string, opts: { keepPreviousData?: boolean } = {}) {
  const keep = opts.keepPreviousData ?? false
  const [data, setData] = useState<T | null>(null)
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(true)
  // 请求序号：回来的响应不是最新一次发的就不要
  const seq = useRef(0)

  const reload = useCallback(async (): Promise<boolean> => {
    const n = ++seq.current
    try {
      const d = await api.get<T>(url)
      if (n !== seq.current) return false
      setData(d)
      setError('')
      return true
    } catch (e) {
      if (n === seq.current) setError((e as Error).message)
      return false
    } finally {
      if (n === seq.current) setLoading(false)
    }
  }, [url])

  useEffect(() => {
    if (!keep) setData(null)
    setError('')
    setLoading(true)
    void reload()
  }, [reload, keep])

  return { data, error, loading, reload }
}

/**
 * 服务端的学习日。"今天"以服务端为准：凌晨 4 点换日、时区都跟服务端一致，不用浏览器的时间自己算。
 * App 从 /api/me 拿到后提供；数据还没到时是空字符串，依赖它的文案此时显示为占位。
 */
export const TodayContext = createContext('')
export function useToday(): string {
  return useContext(TodayContext)
}
