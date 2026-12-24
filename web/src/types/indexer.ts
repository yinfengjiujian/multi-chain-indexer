// LoginResponse 对应 POST /api/v1/auth/login 返回结构。
// LoginResponse mirrors the JSON payload returned by POST /api/v1/auth/login.
export interface LoginResponse {
  token: string
  username: string
  expiresAt: number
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
