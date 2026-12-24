const TOKEN_KEY = 'mci_admin_token'

// UnauthorizedError 标记 HTTP 401 未授权错误，供路由与请求层统一退回登录页。
// UnauthorizedError marks HTTP 401 responses so callers can redirect back to /login.
export class UnauthorizedError extends Error {
  constructor() {
    super('登录已过期，请重新登录')
    this.name = 'UnauthorizedError'
  }
}

// getStoredToken 读取浏览器保存的 Bearer Token。
// getStoredToken reads the saved bearer token from localStorage.
export function getStoredToken(): string {
  return localStorage.getItem(TOKEN_KEY) || ''
}

// setStoredToken 持久化 Bearer Token。
// setStoredToken saves the bearer token into localStorage.
export function setStoredToken(token: string) {
  localStorage.setItem(TOKEN_KEY, token)
}

// clearStoredToken 清除本地登录态。
// clearStoredToken clears the stored bearer token.
export function clearStoredToken() {
  localStorage.removeItem(TOKEN_KEY)
}

// authFetch 自动附带 Authorization: Bearer 头并统一拦截 401。
// authFetch attaches the bearer token header and throws UnauthorizedError on HTTP 401.
export async function authFetch(url: string, init?: RequestInit): Promise<Response> {
  const token = getStoredToken()
  const headers = new Headers(init?.headers)
  if (token) {
    headers.set('Authorization', `Bearer ${token}`)
  }
  const res = await fetch(url, { ...init, headers })
  if (res.status === 401) {
    clearStoredToken()
    throw new UnauthorizedError()
  }
  return res
}
