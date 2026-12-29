// LoginResponse 对应 POST /api/v1/auth/login 返回结构。
// LoginResponse mirrors the JSON payload returned by POST /api/v1/auth/login.
export interface LoginResponse {
  token: string
  username: string
  expiresAt: number
}

// ChainItem 对应后端 GET /api/v1/chains 返回的单条链网络信息。
// ChainItem mirrors a single network row returned by GET /api/v1/chains.
export interface ChainItem {
  chainNetworkId: number
  network: string
  chainType?: string
  isDefault: boolean
  active: boolean
}

// IndexStatus 对应后端 GET /api/v1/status 返回结构。
// IndexStatus mirrors the JSON response of GET /api/v1/status.
export interface IndexStatus {
  chainNetworkId: number
  synced: boolean
  lastBlock: number
  lastHash: string
  network?: string
  chainHead?: number
  lag?: number
}

// TaskOverview 对应后端 GET /api/v1/tasks 中的单条任务进度记录。
// TaskOverview mirrors a single task row returned by GET /api/v1/tasks.
export interface TaskOverview {
  taskKey: string
  decoderName: string
  decoderVersion: string
  scopeName: string
  enabled: boolean
  lastScannedHeight: number
  lastBlockHash: string
  reorgEvents: number
}

// TasksResponse 对应后端 GET /api/v1/tasks 返回结构。
// TasksResponse mirrors the JSON response of GET /api/v1/tasks.
export interface TasksResponse {
  items: TaskOverview[]
  count: number
}

// TransferItem 对应后端 transferDTO，amountRaw 保持十进制字符串避免 JS Number 丢失 uint256 精度。
// TransferItem mirrors backend transferDTO; amountRaw stays a decimal string to preserve uint256 precision.
export interface TransferItem {
  id: number
  taskKey: string
  taskKeys: string[]
  blockHeight: number
  txHash: string
  eventIndex: string
  tokenAddress: string
  tokenSymbol?: string
  tokenDecimals?: number
  fromAddress: string
  toAddress: string
  amountRaw: string
  transferType: string
  decoderName: string
  decoderVersion: string
}

// TransfersResponse 对应后端 GET /api/v1/transfers 返回结构。
// TransfersResponse mirrors the JSON response of GET /api/v1/transfers.
export interface TransfersResponse {
  items: TransferItem[]
  count: number
  nextCursorBlock?: number
  nextCursorId?: number
}

// KeysetCursor 描述 Keyset 分页游标。
// KeysetCursor represents a (block, id) keyset pagination cursor.
export interface KeysetCursor {
  block: number
  id: number
}

// TransferQuery 描述前端发起转账列表查询时的筛选与分页参数。
// TransferQuery describes filter and pagination parameters sent to /api/v1/transfers.
export interface TransferQuery {
  taskKey: string
  address: string
  token: string
  limit: number
  cursor?: KeysetCursor | null
}

// WatchedAddress 对应后端 /api/v1/watched-addresses 的单条监听地址。
// WatchedAddress mirrors a watched_address entry returned by the admin API.
export interface WatchedAddress {
  id: number
  chainNetworkId: number
  address: string
  label: string
  enabled: boolean
  createdAt: string
  updatedAt: string
}

// WebhookEndpoint 对应后端 /api/v1/webhooks 的回调端点配置（仅含密钥环境变量名）。
// WebhookEndpoint mirrors a webhook_endpoint entry storing only secretEnvKey.
export interface WebhookEndpoint {
  id: number
  chainNetworkId: number
  name: string
  url: string
  secretEnvKey: string
  events: string[]
  enabled: boolean
  createdAt: string
  updatedAt: string
}

// WebhookDelivery 对应后端 /api/v1/webhook-deliveries 的投递审计记录。
// WebhookDelivery mirrors a webhook_delivery audit record.
export interface WebhookDelivery {
  id: number
  endpointId: number
  endpointName: string
  endpointUrl: string
  chainNetworkId: number
  taskKey: string
  eventId: string
  payload: string
  status: string
  attemptCount: number
  lastHttpStatus: number
  lastError: string
  nextRetryAt?: string
  createdAt: string
  updatedAt: string
}

// FailedEvent 对应后端 /api/v1/failed-events 的死信记录。
// FailedEvent mirrors a failed_events dead-letter queue record.
export interface FailedEvent {
  id: number
  chainNetworkId: number
  taskKey: string
  blockNumber: number
  txHash: string
  eventIndex: string
  decoderName: string
  decoderVersion: string
  errorMessage: string
  rawPayload: string
  status: string
  retryCount: number
  createdAt: string
  updatedAt: string
}

// BackfillConfig 对应 GET /api/v1/backfill-config（绝不含明文 Key 或 URL）。
// BackfillConfig mirrors backfill capability flags without exposing secrets.
export interface BackfillConfig {
  network: string
  chainNetworkId: number
  chainType?: 'evm' | 'tron' | 'solana' | string
  alchemyReady: boolean
  providers?: string[]
  rpcRangeReady: boolean
  expectedEnvHint: string
}

// BackfillJob 对应后端 /api/v1/backfill-jobs 的单条独立回填任务。
// BackfillJob mirrors a historical backfill job row.
export interface BackfillJob {
  id: number
  chainNetworkId: number
  mode: 'rpc_range' | 'alchemy' | 'trongrid' | 'helius' | string
  taskKey: string
  addresses: string[]
  categories: string[]
  fromHeight: number
  toHeight: number
  fromTime?: string
  toTime?: string
  currentHeight: number
  pageKey?: string
  status: 'pending' | 'running' | 'completed' | 'failed' | 'cancelled'
  scannedCount: number
  insertedCount: number
  lastError: string
  createdAt: string
  updatedAt: string
}

// SyncGap 对应后端 /api/v1/sync-gaps 的区块同步缺口记录。
// SyncGap mirrors a sync_gap record returned by the admin API.
export interface SyncGap {
  id: number
  chainNetworkId: number
  fromHeight: number
  toHeight: number
  reason: string
  status: 'open' | 'backfilling' | 'resolved' | 'ignored'
  backfillJobId?: number
  createdAt: string
  updatedAt: string
}
