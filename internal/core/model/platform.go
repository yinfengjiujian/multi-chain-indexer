package model

import "time"

// WatchedAddress 表示 watched_address 表中的业务监听地址记录。
// WatchedAddress represents a business watched address row stored in watched_address.
type WatchedAddress struct {
	ID             int64     `json:"id"`
	ChainNetworkID uint64    `json:"chainNetworkId"`
	Address        string    `json:"address"`
	Label          string    `json:"label"`
	Enabled        bool      `json:"enabled"`
	CreatedAt      time.Time `json:"createdAt"`
	UpdatedAt      time.Time `json:"updatedAt"`
}

// WebhookEndpoint 表示 webhook_endpoint 表中的回调端点配置（仅存环境变量引用名，不存明文密钥）。
// WebhookEndpoint represents a webhook endpoint configuration storing only the secret env-var name.
type WebhookEndpoint struct {
	ID             int64     `json:"id"`
	ChainNetworkID uint64    `json:"chainNetworkId"`
	Name           string    `json:"name"`
	URL            string    `json:"url"`
	SecretEnvKey   string    `json:"secretEnvKey"`
	Events         []string  `json:"events"`
	Enabled        bool      `json:"enabled"`
	CreatedAt      time.Time `json:"createdAt"`
	UpdatedAt      time.Time `json:"updatedAt"`
}

// WebhookDelivery 表示 webhook_delivery 表中的投递审计与重试记录。
// WebhookDelivery represents a delivery audit record joined with its endpoint name and URL.
type WebhookDelivery struct {
	ID             int64      `json:"id"`
	EndpointID     int64      `json:"endpointId"`
	EndpointName   string     `json:"endpointName"`
	EndpointURL    string     `json:"endpointUrl"`
	ChainNetworkID uint64     `json:"chainNetworkId"`
	TaskKey        string     `json:"taskKey"`
	EventID        string     `json:"eventId"`
	Payload        string     `json:"payload"`
	Status         string     `json:"status"`
	AttemptCount   int        `json:"attemptCount"`
	LastHTTPStatus int        `json:"lastHttpStatus"`
	LastError      string     `json:"lastError"`
	NextRetryAt    *time.Time `json:"nextRetryAt,omitempty"`
	CreatedAt      time.Time  `json:"createdAt"`
	UpdatedAt      time.Time  `json:"updatedAt"`
}

// FailedEvent 表示 failed_events 死信队列中的异常解码事件记录。
// FailedEvent represents a dead-letter queue record stored in failed_events.
type FailedEvent struct {
	ID             int64     `json:"id"`
	ChainNetworkID uint64    `json:"chainNetworkId"`
	TaskKey        string    `json:"taskKey"`
	BlockNumber    uint64    `json:"blockNumber"`
	TxHash         string    `json:"txHash"`
	EventIndex     string    `json:"eventIndex"`
	DecoderName    string    `json:"decoderName"`
	DecoderVersion string    `json:"decoderVersion"`
	ErrorMessage   string    `json:"errorMessage"`
	RawPayload     string    `json:"rawPayload"`
	Status         string    `json:"status"`
	RetryCount     int       `json:"retryCount"`
	CreatedAt      time.Time `json:"createdAt"`
	UpdatedAt      time.Time `json:"updatedAt"`
}
