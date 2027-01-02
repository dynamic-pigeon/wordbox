import { useEffect, useState } from 'react'
import { api } from './api'
import { parsePath, useHashRoute, useToast } from './hooks'
import { Nav } from './components/Nav'
import { Spinner } from './components/Bits'
import { Home } from './pages/Home'
import { Study } from './pages/Study'
import { Library } from './pages/Library'
import { Stats } from './pages/Stats'
import { Settings } from './pages/Settings'
import { Login } from './pages/Login'

export default function App() {
  // null = 还在确认登录状态
  const [authed, setAuthed] = useState<boolean | null>(null)
  const { path, navigate } = useHashRoute()
  const { page, param } = parsePath(path)
  const { items: toasts, dismiss: dismissToast } = useToast()

  // 启动时确认一次；之后任何接口返回 401 都切回登录页（会话过期 / 服务重启）
  useEffect(() => {
    api
      .me()
      .then(() => setAuthed(true))
      .catch(() => setAuthed(false))
    const onUnauthorized = () => setAuthed(false)
    window.addEventListener('wordbox:unauthorized', onUnauthorized)
    return () => window.removeEventListener('wordbox:unauthorized', onUnauthorized)
  }, [])

  // 让锚点变化时把焦点归还给页面，保证快捷键可用
  useEffect(() => {
    if (!(document.activeElement instanceof HTMLElement)) return
    if (document.activeElement.tagName === 'INPUT' || document.activeElement.tagName === 'TEXTAREA') document.activeElement.blur()
  }, [path])

  if (authed === null) {
    return (
      <div className="app view-loading">
        <Spinner />
      </div>
    )
  }
  if (!authed) return <Login onLogin={() => setAuthed(true)} />

  return (
    <div className={`app view-${page}`}>
      <Nav path={path} navigate={navigate} />
      <main className={`page${page === 'study' ? ' page-study' : ''}`}>
        {page === 'home' && <Home navigate={navigate} />}
        {page === 'study' && <Study navigate={navigate} />}
        {page === 'library' && <Library selectedId={param} navigate={navigate} />}
        {page === 'stats' && <Stats navigate={navigate} />}
        {page === 'settings' && <Settings />}
        {page !== 'home' && page !== 'study' && page !== 'library' && page !== 'stats' && page !== 'settings' && (
          <div className="empty">
            <h3>页面不存在</h3>
            <p>
              回到 <a href="#/">首页</a>
            </p>
          </div>
        )}
      </main>
      <div className="toast-wrap" aria-live="polite">
        {toasts.map((t) => (
          <div key={t.id} className={`toast${t.action ? ' with-action' : ''}`}>
            {t.text}
            {t.action && (
              <button
                type="button"
                className="toast-action"
                onClick={() => {
                  t.action?.onClick()
                  dismissToast(t.id)
                }}
              >
                {t.action.label}
              </button>
            )}
          </div>
        ))}
      </div>
    </div>
  )
}
