package model

import "time"

// WatchedAddress 表示 watched_address 表中的业务监听地址记录。
// WatchedAddress represents a business watched address row stored in watched_address.
type WatchedAddress struct {
	// 自增主键 ID（同时作为增量热加载游标）。
	// Monotonic primary key (also used as the reload cursor).
	ID int64 `json:"id"`
	// 所属链网络 ID。
	// Owning chain network ID.
	ChainNetworkID uint64 `json:"chainNetworkId"`
	// 监听地址（EVM 小写；Base58 区分大小写）。
	// Watched address string.
	Address string `json:"address"`
	// 业务备注标签（如商户充币地址）。
	// Human-readable label.
	Label string `json:"label"`
	// 是否启用监听（false 时热加载器会从内存移除）。
	// Whether watching is enabled.
	Enabled bool `json:"enabled"`
	// 记录创建时间。
	// Creation timestamp.
	CreatedAt time.Time `json:"createdAt"`
	// 最近更新时间。
	// Last update timestamp.
	UpdatedAt time.Time `json:"updatedAt"`
}

// WebhookEndpoint 表示 webhook_endpoint 表中的回调端点配置（仅存环境变量引用名，不存明文密钥）。
// WebhookEndpoint represents a webhook endpoint configuration storing only the secret env-var name.
type WebhookEndpoint struct {
	// 自增主键 ID。
	// Primary key ID.
	ID int64 `json:"id"`
	// 所属链网络 ID。
	// Owning chain network ID.
	ChainNetworkID uint64 `json:"chainNetworkId"`
	// 网络内唯一端点名称。
	// Unique endpoint name per network.
	Name string `json:"name"`
	// 回调接收 URL（仅允许 http / https）。
	// Destination HTTP/HTTPS callback URL.
	URL string `json:"url"`
	// HMAC 签名密钥所在的环境变量名（严禁存明文密钥）。
	// Environment variable name holding the HMAC signing secret.
	SecretEnvKey string `json:"secretEnvKey"`
	// 订阅的事件类型列表（如 transfer / reorg）。
	// Subscribed event names.
	Events []string `json:"events"`
	// 是否启用该回调端点。
	// Whether this endpoint is enabled.
	Enabled bool `json:"enabled"`
	// 创建时间。
	// Creation timestamp.
	CreatedAt time.Time `json:"createdAt"`
	// 最近更新时间。
	// Last update timestamp.
	UpdatedAt time.Time `json:"updatedAt"`
}

// WebhookDelivery 表示 webhook_delivery 表中的投递审计与重试记录。
// WebhookDelivery represents a delivery audit record joined with its endpoint name and URL.
type WebhookDelivery struct {
	// 投递记录自增主键 ID。
	// Primary key ID.
	ID int64 `json:"id"`
	// 关联的回调端点 ID。
	// Referenced webhook_endpoint.id.
	EndpointID int64 `json:"endpointId"`
	// 联表带出的端点名称。
	// Joined endpoint name.
	EndpointName string `json:"endpointName"`
	// 联表带出的回调 URL。
	// Joined endpoint URL.
	EndpointURL string `json:"endpointUrl"`
	// 所属链网络 ID。
	// Owning chain network ID.
	ChainNetworkID uint64 `json:"chainNetworkId"`
	// 产生该事件的索引任务名。
	// Originating task key.
	TaskKey string `json:"taskKey"`
	// 供下游幂等去重的唯一事件 ID。
	// Idempotent event identifier.
	EventID string `json:"eventId"`
	// 待投递的 JSON 载荷字符串。
	// JSON payload body string.
	Payload string `json:"payload"`
	// 曾开始投递的内部标记；即使人工重试也保留。
	// Internal possible-dispatch marker retained across manual retries.
	DispatchStarted bool `json:"-"`
	// 当前状态（pending / retrying / delivered / failed / revoked）。
	// Current delivery status.
	Status string `json:"status"`
	// 已尝试投递次数。
	// Attempt counter.
	AttemptCount int `json:"attemptCount"`
	// 最近一次 HTTP 响应状态码。
	// Last observed HTTP status code.
	LastHTTPStatus int `json:"lastHttpStatus"`
	// 最近一次投递失败原因摘要。
	// Last error summary.
	LastError string `json:"lastError"`
	// 下次退避重试时间（无则为空）。
	// Scheduled next retry timestamp, if any.
	NextRetryAt *time.Time `json:"nextRetryAt,omitempty"`
	// 创建时间。
	// Creation timestamp.
	CreatedAt time.Time `json:"createdAt"`
	// 最近更新时间。
	// Last update timestamp.
	UpdatedAt time.Time `json:"updatedAt"`
}

// FailedEvent 表示 failed_events 死信队列中的异常解码事件记录。
// FailedEvent represents a dead-letter queue record stored in failed_events.
type FailedEvent struct {
	// 死信记录自增主键 ID。
	// Primary key ID.
	ID int64 `json:"id"`
	// 所属链网络 ID。
	// Owning chain network ID.
	ChainNetworkID uint64 `json:"chainNetworkId"`
	// 失败发生的任务标识。
	// Task key where decoding failed.
	TaskKey string `json:"taskKey"`
	// 失败事件所在区块高度。
	// Block height of the failed event.
	BlockNumber uint64 `json:"blockNumber"`
	// 失败事件所在交易哈希。
	// Transaction hash of the failed event.
	TxHash string `json:"txHash"`
	// 事件定位标识。
	// Event position locator.
	EventIndex string `json:"eventIndex"`
	// 触发失败的解码器名称。
	// Decoder name.
	DecoderName string `json:"decoderName"`
	// 触发失败的解码器版本号。
	// Decoder version.
	DecoderVersion string `json:"decoderVersion"`
	// 错误原因摘要。
	// Error summary message.
	ErrorMessage string `json:"errorMessage"`
	// 供排查或重放的原始事件 JSON 快照。
	// Raw event JSON snapshot for inspection/replay.
	RawPayload string `json:"rawPayload"`
	// 处理状态（open / ignored / replayed）。
	// Triage status.
	Status string `json:"status"`
	// 累计重放/重试次数。
	// Retry counter.
	RetryCount int `json:"retryCount"`
	// 首次写入时间。
	// Creation timestamp.
	CreatedAt time.Time `json:"createdAt"`
	// 最近更新时间。
	// Last update timestamp.
	UpdatedAt time.Time `json:"updatedAt"`
}
