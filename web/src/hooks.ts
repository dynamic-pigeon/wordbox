import { useCallback, useEffect, useState } from 'react'

/** 极简 hash 路由：#/study、#/library/12 */
export function useHashRoute() {
  const [path, setPath] = useState(() => normalize(location.hash))
  useEffect(() => {
    const onChange = () => {
      setPath(normalize(location.hash))
      window.scrollTo({ top: 0 })
    }
    window.addEventListener('hashchange', onChange)
    return () => window.removeEventListener('hashchange', onChange)
  }, [])
  const navigate = useCallback((to: string) => {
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

export function useLocalStorage<T>(key: string, initial: T): [T, (v: T | ((p: T) => T)) => void] {
  const [value, setValue] = useState<T>(() => {
    try {
      const raw = localStorage.getItem(key)
      return raw ? (JSON.parse(raw) as T) : initial
    } catch {
      return initial
    }
  })
  const set = useCallback(
    (v: T | ((p: T) => T)) => {
      setValue((prev) => {
        const next = typeof v === 'function' ? (v as (p: T) => T)(prev) : v
        try {
          localStorage.setItem(key, JSON.stringify(next))
        } catch {
          /* ignore */
        }
        return next
      })
    },
    [key],
  )
  return [value, set]
}

export function useToast() {
  const [items, setItems] = useState<{ id: number; text: string }[]>([])
  useEffect(() => {
    let seq = 0
    const onToast = (e: Event) => {
      const text = String((e as CustomEvent).detail ?? '')
      const id = ++seq
      setItems((l) => [...l, { id, text }])
      window.setTimeout(() => setItems((l) => l.filter((x) => x.id !== id)), 2200)
    }
    window.addEventListener('wordbox:toast', onToast)
    return () => window.removeEventListener('wordbox:toast', onToast)
  }, [])
  return items
}
