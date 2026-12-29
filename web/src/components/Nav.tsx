import { Icon, type IconName } from './Icon'

const tabs: { path: string; label: string; icon: IconName }[] = [
  { path: '/', label: '首页', icon: 'home' },
  { path: '/study', label: '学习', icon: 'book' },
  { path: '/library', label: '词库', icon: 'library' },
  { path: '/stats', label: '统计', icon: 'chart' },
  { path: '/settings', label: '设置', icon: 'sliders' },
]

export function Nav({ path, navigate }: { path: string; navigate: (p: string) => void }) {
  return (
    <nav className="nav">
      <div className="nav-inner">
        <button className="nav-brand" onClick={() => navigate('/')} aria-label="wordbox 首页">
          wordbox
        </button>
        <div className="nav-tabs">
          {tabs.map((t) => {
            const active = t.path === '/' ? path === '/' || path.startsWith('/items') : path.startsWith(t.path)
            return (
              <button key={t.path} className={`nav-tab${active ? ' active' : ''}`} onClick={() => navigate(t.path)}>
                <Icon name={t.icon} size={22} />
                <span>{t.label}</span>
              </button>
            )
          })}
        </div>
      </div>
    </nav>
  )
}
