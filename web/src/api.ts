export class ApiError extends Error {
  status: number
  constructor(status: number, message: string) {
    super(message)
    this.status = status
  }
}

/** 会话失效（401）时广播；App 收到后切回登录页 */
export const UNAUTHORIZED_EVENT = 'wordbox:unauthorized'

async function request<T>(method: string, url: string, body?: unknown): Promise<T> {
  const res = await fetch(url, {
    method,
    credentials: 'same-origin',
    // 写请求一律 JSON：服务端对带 Cookie 的写请求要求 application/json（挡掉表单跨站伪造）
    headers: method === 'GET' ? undefined : { 'Content-Type': 'application/json' },
    body: method === 'GET' ? undefined : JSON.stringify(body ?? {}),
  })
  const text = await res.text()
  let data: unknown = null
  if (text) {
    try {
      data = JSON.parse(text)
    } catch {
      data = null
    }
  }
  if (!res.ok) {
    if (res.status === 401 && !url.startsWith('/api/login')) window.dispatchEvent(new Event(UNAUTHORIZED_EVENT))
    const msg = (data as { error?: string } | null)?.error ?? res.statusText
    throw new ApiError(res.status, msg)
  }
  return data as T
}

export const api = {
  get: <T>(url: string) => request<T>('GET', url),
  post: <T>(url: string, body?: unknown) => request<T>('POST', url, body),
  put: <T>(url: string, body?: unknown) => request<T>('PUT', url, body),
  patch: <T>(url: string, body?: unknown) => request<T>('PATCH', url, body),
  del: <T>(url: string) => request<T>('DELETE', url),
  login: (username: string, password: string) =>
    request<{ ok: true; username: string }>('POST', '/api/login', { username, password }),
  logout: () => request<{ ok: true }>('POST', '/api/logout'),
  me: () =>
    request<{ username: string; via: string; version: string; data_dir: string; db: string }>('GET', '/api/me'),
}

export function exportUrl(format: 'json' | 'csv') {
  return `/api/export?format=${format}`
}
