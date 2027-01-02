import { useCallback, useEffect, useState, type ReactNode } from 'react'
import { api, UNAUTHORIZED_EVENT } from './api'
import { TodayContext, parsePath, useHashRoute, type Navigate } from './hooks'
import { useToast } from './toast'
import { Nav } from './components/Nav'
import { Spinner } from './components/Bits'
import { Home } from './pages/Home'
import { Study } from './pages/Study'
import { Library } from './pages/Library'
import { Stats } from './pages/Stats'
import { Settings } from './pages/Settings'
import { Login } from './pages/Login'

type PageProps = { navigate: Navigate; param: string; logout: () => void }

/** 路由表：page 名 → 渲染函数。新增页面在这里加一行 */
const PAGES: Record<string, (p: PageProps) => ReactNode> = {
  home: ({ navigate }) => <Home navigate={navigate} />,
  study: ({ navigate }) => <Study navigate={navigate} />,
  library: ({ param, navigate }) => <Library selectedId={param} navigate={navigate} />,
  stats: ({ navigate }) => <Stats navigate={navigate} />,
  settings: ({ logout }) => <Settings onLogout={logout} />,
}

export default function App() {
  // null = 还在确认登录状态
  const [authed, setAuthed] = useState<boolean | null>(null)
  const [today, setToday] = useState('')
  const { path, navigate } = useHashRoute()
  const { page, param } = parsePath(path)
  const { items: toasts, dismiss: dismissToast } = useToast()

  // 向服务端确认登录状态，顺带拿学习日
  const confirm = useCallback(
    () =>
      api.me().then((me) => {
        setToday(me.today)
        setAuthed(true)
      }),
    [],
  )

  useEffect(() => {
    confirm().catch(() => setAuthed(false))
    // 之后任何接口返回 401 都切回登录页（会话过期 / 服务重启）
    const onUnauthorized = () => setAuthed(false)
    // 页面放了一夜回来时刷新学习日；刷不到不影响登录状态
    const onVisible = () => {
      if (document.visibilityState === 'visible') api.me().then((me) => setToday(me.today)).catch(() => undefined)
    }
    window.addEventListener(UNAUTHORIZED_EVENT, onUnauthorized)
    window.addEventListener('visibilitychange', onVisible)
    return () => {
      window.removeEventListener(UNAUTHORIZED_EVENT, onUnauthorized)
      window.removeEventListener('visibilitychange', onVisible)
    }
  }, [confirm])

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
  // 登录成功后要等 /api/me 回来（拿到学习日）再进页面；失败由登录页提示
  if (!authed) return <Login onLogin={confirm} />

  const renderPage = PAGES[page]
  const logout = () => setAuthed(false)

  return (
    <TodayContext.Provider value={today}>
      <div className={`app view-${page}`}>
        <Nav path={path} navigate={navigate} />
        <main className={`page${page === 'study' ? ' page-study' : ''}`}>
          {renderPage ? (
            renderPage({ navigate, param, logout })
          ) : (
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
    </TodayContext.Provider>
  )
}
