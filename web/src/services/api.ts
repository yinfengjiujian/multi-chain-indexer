import type {
  IndexStatus,
  LoginResponse,
  TasksResponse,
  TransferQuery,
  TransfersResponse,
} from '@/types/indexer'
import { authFetch, setStoredToken } from './http'

// loginRequest 调用后端登录接口并在成功后持久化 Token。
// loginRequest authenticates admin credentials and persists the returned token.
export async function loginRequest(username: string, password: string): Promise<LoginResponse> {
  const res = await fetch('/api/v1/auth/login', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ username, password }),
  })
  if (!res.ok) {
    const data = await res.json().catch(() => ({}))
    throw new Error(data.error || `登录失败 (HTTP ${res.status})`)
  }
  const body: LoginResponse = await res.json()
  setStoredToken(body.token)
  return body
}

// fetchMe 校验当前 Token 是否有效并返回用户名。
// fetchMe validates the stored token and returns the authenticated username.
export async function fetchMe(): Promise<{ username: string }> {
  const res = await authFetch('/api/v1/auth/me')
  if (!res.ok) throw new Error(`HTTP ${res.status}`)
  return res.json()
}

// fetchHealth 请求存活检查接口。
// fetchHealth probes GET /healthz.
export async function fetchHealth(): Promise<boolean> {
  const res = await fetch('/healthz')
  return res.ok
}

// fetchStatus 请求索引器同步状态。
// fetchStatus fetches GET /api/v1/status.
export async function fetchStatus(): Promise<IndexStatus> {
  const res = await authFetch('/api/v1/status')
  if (!res.ok) throw new Error(`status request failed: HTTP ${res.status}`)
  return res.json()
}

// fetchTasks 请求任务声明、游标进度与 Reorg 计数。
// fetchTasks fetches GET /api/v1/tasks.
export async function fetchTasks(): Promise<TasksResponse> {
  const res = await authFetch('/api/v1/tasks')
  if (!res.ok) throw new Error(`tasks request failed: HTTP ${res.status}`)
  return res.json()
}

// fetchTransfers 按筛选条件与可选 Keyset 游标查询转账流水。
// fetchTransfers fetches GET /api/v1/transfers with optional keyset cursor parameters.
export async function fetchTransfers(q: TransferQuery): Promise<TransfersResponse> {
  const params = new URLSearchParams()
  if (q.taskKey.trim()) params.set('task_key', q.taskKey.trim())
  if (q.address.trim()) params.set('address', q.address.trim())
  if (q.token.trim()) params.set('token', q.token.trim())
  params.set('limit', String(q.limit))
  if (q.cursor) {
    params.set('cursor_block', String(q.cursor.block))
    params.set('cursor_id', String(q.cursor.id))
  }

  const res = await authFetch(`/api/v1/transfers?${params.toString()}`)
  if (!res.ok) {
    const body = await res.text()
    throw new Error(`transfers request failed: HTTP ${res.status} ${body}`)
  }
  return res.json()
}
