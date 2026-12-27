import type {
  BackfillConfig,
  BackfillJob,
  ChainItem,
  FailedEvent,
  IndexStatus,
  LoginResponse,
  SyncGap,
  TasksResponse,
  TransferQuery,
  TransfersResponse,
  WatchedAddress,
  WebhookDelivery,
  WebhookEndpoint,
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

// 当前前端全局选中的网络键名（为空时由后端使用默认网络）。
// Active network key appended to API requests (empty delegates to backend default).
let activeNetwork = ''

// setActiveNetwork 设置后续所有按网络查询接口自动附加的 ?network= 参数。
// setActiveNetwork sets the global ?network= query parameter applied to API requests.
export function setActiveNetwork(network: string): void {
  activeNetwork = network.trim()
}

// withNetwork 为目标 API URL 自动附加当前选中的 ?network= 参数（不覆盖显式参数）。
// withNetwork appends ?network=<activeNetwork> when set and not already present.
function withNetwork(url: string): string {
  if (!activeNetwork || url.includes('network=')) return url
  return `${url}${url.includes('?') ? '&' : '?'}network=${encodeURIComponent(activeNetwork)}`
}

// fetchChains 请求全部可查看的链网络（含正在采集的链与数据库中的历史只读链）。
// fetchChains fetches GET /api/v1/chains including both live and inactive historical networks.
export async function fetchChains(): Promise<{ items: ChainItem[]; count: number }> {
  const res = await authFetch('/api/v1/chains')
  if (!res.ok) throw new Error(await parseJSONError(res, '加载链网络列表失败'))
  return res.json()
}

// fetchStatus 请求索引器同步状态。
// fetchStatus fetches GET /api/v1/status.
export async function fetchStatus(): Promise<IndexStatus> {
  const res = await authFetch(withNetwork('/api/v1/status'))
  if (!res.ok) throw new Error(`status request failed: HTTP ${res.status}`)
  return res.json()
}

// fetchTasks 请求任务声明、游标进度与 Reorg 计数。
// fetchTasks fetches GET /api/v1/tasks.
export async function fetchTasks(): Promise<TasksResponse> {
  const res = await authFetch(withNetwork('/api/v1/tasks'))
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

  const res = await authFetch(withNetwork(`/api/v1/transfers?${params.toString()}`))
  if (!res.ok) {
    const body = await res.text()
    throw new Error(`transfers request failed: HTTP ${res.status} ${body}`)
  }
  return res.json()
}

// parseJSONError 提取后端 JSON error 字段作为可读错误消息。
// parseJSONError extracts a sanitized error string from JSON error responses.
async function parseJSONError(res: Response, fallback: string): Promise<string> {
  const data = await res.json().catch(() => ({}))
  return data.error || `${fallback} (HTTP ${res.status})`
}

// fetchWatchedAddresses 查询监听地址列表。
// fetchWatchedAddresses fetches GET /api/v1/watched-addresses.
export async function fetchWatchedAddresses(): Promise<{ items: WatchedAddress[]; count: number }> {
  const res = await authFetch(withNetwork('/api/v1/watched-addresses'))
  if (!res.ok) throw new Error(await parseJSONError(res, '加载监听地址失败'))
  return res.json()
}

// createWatchedAddress 新增或更新监听地址。
// createWatchedAddress calls POST /api/v1/watched-addresses.
export async function createWatchedAddress(payload: {
  address: string
  label: string
  enabled: boolean
}): Promise<WatchedAddress> {
  const res = await authFetch(withNetwork('/api/v1/watched-addresses'), {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(payload),
  })
  if (!res.ok) throw new Error(await parseJSONError(res, '保存监听地址失败'))
  return res.json()
}

// updateWatchedAddress 更新监听地址备注或启停状态。
// updateWatchedAddress calls PATCH /api/v1/watched-addresses/:id.
export async function updateWatchedAddress(
  id: number,
  payload: { label?: string; enabled?: boolean },
): Promise<WatchedAddress> {
  const res = await authFetch(withNetwork(`/api/v1/watched-addresses/${id}`), {
    method: 'PATCH',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(payload),
  })
  if (!res.ok) throw new Error(await parseJSONError(res, '更新监听地址失败'))
  return res.json()
}

// deleteWatchedAddress 删除监听地址。
// deleteWatchedAddress calls DELETE /api/v1/watched-addresses/:id.
export async function deleteWatchedAddress(id: number): Promise<void> {
  const res = await authFetch(withNetwork(`/api/v1/watched-addresses/${id}`), { method: 'DELETE' })
  if (!res.ok) throw new Error(await parseJSONError(res, '删除监听地址失败'))
}

// fetchWebhooks 查询 Webhook 回调端点列表。
// fetchWebhooks fetches GET /api/v1/webhooks.
export async function fetchWebhooks(): Promise<{ items: WebhookEndpoint[]; count: number }> {
  const res = await authFetch(withNetwork('/api/v1/webhooks'))
  if (!res.ok) throw new Error(await parseJSONError(res, '加载 Webhook 端点失败'))
  return res.json()
}

// createWebhook 新增或更新 Webhook 端点。
// createWebhook calls POST /api/v1/webhooks.
export async function createWebhook(payload: {
  name: string
  url: string
  secretEnvKey: string
  events: string[]
  enabled: boolean
}): Promise<WebhookEndpoint> {
  const res = await authFetch(withNetwork('/api/v1/webhooks'), {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(payload),
  })
  if (!res.ok) throw new Error(await parseJSONError(res, '保存 Webhook 端点失败'))
  return res.json()
}

// updateWebhook 更新 Webhook 端点启停或配置。
// updateWebhook calls PATCH /api/v1/webhooks/:id.
export async function updateWebhook(
  id: number,
  payload: { url?: string; secretEnvKey?: string; events?: string[]; enabled?: boolean },
): Promise<WebhookEndpoint> {
  const res = await authFetch(withNetwork(`/api/v1/webhooks/${id}`), {
    method: 'PATCH',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(payload),
  })
  if (!res.ok) throw new Error(await parseJSONError(res, '更新 Webhook 端点失败'))
  return res.json()
}

// deleteWebhook 删除 Webhook 端点。
// deleteWebhook calls DELETE /api/v1/webhooks/:id.
export async function deleteWebhook(id: number): Promise<void> {
  const res = await authFetch(withNetwork(`/api/v1/webhooks/${id}`), { method: 'DELETE' })
  if (!res.ok) throw new Error(await parseJSONError(res, '删除 Webhook 端点失败'))
}

// fetchWebhookDeliveries 查询 Webhook 投递审计记录。
// fetchWebhookDeliveries fetches GET /api/v1/webhook-deliveries.
export async function fetchWebhookDeliveries(
  status = '',
  limit = 50,
): Promise<{ items: WebhookDelivery[]; count: number }> {
  const params = new URLSearchParams({ limit: String(limit) })
  if (status) params.set('status', status)
  const res = await authFetch(withNetwork(`/api/v1/webhook-deliveries?${params.toString()}`))
  if (!res.ok) throw new Error(await parseJSONError(res, '加载投递日志失败'))
  return res.json()
}

// retryWebhookDelivery 重置指定投递记录为 pending 以触发重试。
// retryWebhookDelivery calls POST /api/v1/webhook-deliveries/:id/retry.
export async function retryWebhookDelivery(id: number): Promise<void> {
  const res = await authFetch(withNetwork(`/api/v1/webhook-deliveries/${id}/retry`), { method: 'POST' })
  if (!res.ok) throw new Error(await parseJSONError(res, '重试投递失败'))
}

// fetchFailedEvents 查询死信队列记录。
// fetchFailedEvents fetches GET /api/v1/failed-events.
export async function fetchFailedEvents(
  status = '',
  limit = 50,
): Promise<{ items: FailedEvent[]; count: number }> {
  const params = new URLSearchParams({ limit: String(limit) })
  if (status) params.set('status', status)
  const res = await authFetch(withNetwork(`/api/v1/failed-events?${params.toString()}`))
  if (!res.ok) throw new Error(await parseJSONError(res, '加载死信队列失败'))
  return res.json()
}

// updateFailedEventStatus 更新死信记录状态（open / ignored / replayed）。
// updateFailedEventStatus calls POST /api/v1/failed-events/:id/status.
export async function updateFailedEventStatus(
  id: number,
  status: 'open' | 'ignored' | 'replayed',
): Promise<void> {
  const res = await authFetch(withNetwork(`/api/v1/failed-events/${id}/status`), {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ status }),
  })
  if (!res.ok) throw new Error(await parseJSONError(res, '更新死信状态失败'))
}

// fetchBackfillConfig 查询当前网络的双模式回填就绪状态（不含任何 Key）。
// fetchBackfillConfig calls GET /api/v1/backfill-config.
export async function fetchBackfillConfig(): Promise<BackfillConfig> {
  const res = await authFetch(withNetwork('/api/v1/backfill-config'))
  if (!res.ok) throw new Error(await parseJSONError(res, '读取回填配置失败'))
  return res.json()
}

// fetchBackfillJobs 按模式与状态查询历史回填任务列表。
// fetchBackfillJobs calls GET /api/v1/backfill-jobs.
export async function fetchBackfillJobs(
  mode: 'rpc_range' | 'alchemy' | 'trongrid' | 'helius',
  status = '',
): Promise<{ items: BackfillJob[]; count: number }> {
  const params = new URLSearchParams({ mode, limit: '50' })
  if (status) params.set('status', status)
  const res = await authFetch(withNetwork(`/api/v1/backfill-jobs?${params.toString()}`))
  if (!res.ok) throw new Error(await parseJSONError(res, '加载回填任务失败'))
  return res.json()
}

// createBackfillJob 创建一条新的历史回填任务。
// createBackfillJob calls POST /api/v1/backfill-jobs.
export async function createBackfillJob(payload: {
  mode: 'rpc_range' | 'alchemy' | 'trongrid' | 'helius'
  taskKey?: string
  addresses: string[]
  categories: string[]
  fromHeight?: number
  toHeight?: number
  fromTime?: string
  toTime?: string
}): Promise<BackfillJob> {
  const res = await authFetch(withNetwork('/api/v1/backfill-jobs'), {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(payload),
  })
  if (!res.ok) throw new Error(await parseJSONError(res, '创建回填任务失败'))
  return res.json()
}

// cancelBackfillJob 取消指定的待执行或运行中回填任务。
// cancelBackfillJob calls POST /api/v1/backfill-jobs/:id/cancel.
export async function cancelBackfillJob(id: number): Promise<void> {
  const res = await authFetch(withNetwork(`/api/v1/backfill-jobs/${id}/cancel`), { method: 'POST' })
  if (!res.ok) throw new Error(await parseJSONError(res, '取消回填任务失败'))
}

// fetchSyncGaps 查询当前网络的区块同步缺口列表。
// fetchSyncGaps calls GET /api/v1/sync-gaps with optional status filtering.
export async function fetchSyncGaps(
  status = '',
  limit = 50,
): Promise<{ items: SyncGap[]; count: number }> {
  const params = new URLSearchParams({ limit: String(limit) })
  if (status) params.set('status', status)
  const res = await authFetch(withNetwork(`/api/v1/sync-gaps?${params.toString()}`))
  if (!res.ok) throw new Error(await parseJSONError(res, '加载同步缺口失败'))
  return res.json()
}

// updateSyncGapStatus 更新同步缺口状态及可选关联回填任务 ID。
// updateSyncGapStatus calls POST /api/v1/sync-gaps/:id/status.
export async function updateSyncGapStatus(
  id: number,
  status: SyncGap['status'],
  backfillJobId?: number,
): Promise<void> {
  const body: { status: SyncGap['status']; backfillJobId?: number } = { status }
  if (backfillJobId !== undefined) body.backfillJobId = backfillJobId
  const res = await authFetch(withNetwork(`/api/v1/sync-gaps/${id}/status`), {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
  })
  if (!res.ok) throw new Error(await parseJSONError(res, '更新缺口状态失败'))
}
