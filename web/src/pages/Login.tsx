import { FormEvent, useState } from 'react'
import { api, ApiError } from '../api'

/** 登录页：单用户，用户名 / 密码来自服务端环境变量。onLogin 登录成功后由 App 确认会话，失败时抛错 */
export function Login({ onLogin }: { onLogin: () => Promise<void> }) {
  const [username, setUsername] = useState('admin')
  const [password, setPassword] = useState('')
  const [err, setErr] = useState('')
  const [busy, setBusy] = useState(false)

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    if (busy) return
    setBusy(true)
    setErr('')
    try {
      await api.login(username.trim(), password)
      await onLogin()
    } catch (e) {
      const msg = e instanceof ApiError ? e.message : '连不上服务器'
      setErr(msg)
      setBusy(false)
    }
  }

  return (
    <div className="login">
      <form className="login-card" onSubmit={submit}>
        <div className="login-brand">wordbox</div>
        <p className="login-sub">词汇库 · 按遗忘曲线复习</p>
        <div className="field">
          <label htmlFor="login-user">用户名</label>
          <input
            id="login-user"
            className="input"
            autoComplete="username"
            value={username}
            onChange={(e) => setUsername(e.target.value)}
            autoFocus={!username}
          />
        </div>
        <div className="field">
          <label htmlFor="login-pass">密码</label>
          <input
            id="login-pass"
            className="input"
            type="password"
            autoComplete="current-password"
            value={password}
            onChange={(e) => setPassword(e.target.value)}
            autoFocus={!!username}
          />
        </div>
        {err && (
          <p className="login-err" role="alert">
            {err}
          </p>
        )}
        <button className="btn btn-primary btn-lg login-btn" type="submit" disabled={busy || !password}>
          {busy ? '登录中…' : '登录'}
        </button>
      </form>
    </div>
  )
}
