import { useCallback, useEffect, useState } from 'react'

export interface ToastAction {
  label: string
  onClick: () => void
}

/** toast 事件的总线名：toast.show() 发，App 里的 useToast() 收。只在这个文件里出现。 */
const TOAST_EVENT = 'wordbox:toast'

/** 任何地方都能弹一条提示，不用把回调层层传下去 */
export const toast = {
  show(message: string, action?: ToastAction) {
    window.dispatchEvent(new CustomEvent(TOAST_EVENT, { detail: { text: message, action } }))
  },
}

/** 提示的宿主：App 挂一次，返回当前要显示的列表 */
export function useToast() {
  const [items, setItems] = useState<{ id: number; text: string; action?: ToastAction }[]>([])
  const dismiss = useCallback((id: number) => setItems((l) => l.filter((x) => x.id !== id)), [])
  useEffect(() => {
    let seq = 0
    const onToast = (e: Event) => {
      const d = (e as CustomEvent).detail
      const text = typeof d === 'string' ? d : String(d?.text ?? '')
      if (!text) return
      const action = d && typeof d === 'object' ? (d.action as ToastAction | undefined) : undefined
      const id = ++seq
      setItems((l) => [...l, { id, text, action }])
      // 带按钮的多停一会儿，留出点的时间
      window.setTimeout(() => dismiss(id), action ? 8000 : 2200)
    }
    window.addEventListener(TOAST_EVENT, onToast)
    return () => window.removeEventListener(TOAST_EVENT, onToast)
  }, [dismiss])
  return { items, dismiss }
}
