package webhook

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"time"
)

const (
	// SignatureHeader 携带 HMAC-SHA256 载荷签名的 HTTP 请求头名称（格式 sha256=<hex>）。
	// SignatureHeader is the HTTP header carrying the HMAC-SHA256 payload digest (sha256=<hex>).
	SignatureHeader = "X-Indexer-Signature"
)

// RetryConfig 配置 Webhook 投递的指数退避重试参数。
// RetryConfig controls exponential backoff retries for webhook deliveries.
type RetryConfig struct {
	// 最大重试次数（不含首次尝试）。
	// Maximum retry attempts after the initial call.
	MaxRetries int
	// 首次退避等待时间。
	// Initial backoff delay.
	BaseDelay time.Duration
	// 退避等待上限时间。
	// Maximum backoff delay cap.
	MaxDelay time.Duration
}

// Target 描述单个 Webhook 回调端点及其签名密钥。
// Target describes a single webhook endpoint URL and its signing secret bytes.
type Target struct {
	// 回调目标 HTTP/HTTPS URL。
	// Destination callback URL.
	URL string
	// HMAC-SHA256 签名密钥字节（仅在内存中使用）。
	// HMAC-SHA256 signing secret bytes.
	Secret []byte
	// 幂等事件 ID（写入 X-Indexer-Event-Id 请求头）。
	// Idempotent event identifier header value.
	EventID string
}

// DeliveryResult 记录一次投递（含重试）后的尝试次数、最后 HTTP 状态码与错误。
// DeliveryResult summarizes the attempts, final HTTP status code, and error of a dispatch call.
type DeliveryResult struct {
	// 本次调用累计尝试次数。
	// Total HTTP attempts made.
	Attempts int
	// 最后一次收到的 HTTP 状态码（网络失败为 0）。
	// Last HTTP status code (0 on network error).
	StatusCode int
	// 最终错误（成功时为 nil）。
	// Final error (nil on success).
	Err error
}

// Dispatcher 负责使用 HMAC-SHA256 签名并按指数退避策略投递 Webhook JSON 载荷。
// Dispatcher signs JSON payloads with HMAC-SHA256 and delivers them with exponential backoff retries.
type Dispatcher struct {
	// 底层 HTTP 客户端（含超时设置）。
	// Shared HTTP client.
	client *http.Client
	// 退避重试配置。
	// Backoff retry policy.
	retry RetryConfig
}

// NewDispatcher 创建 Webhook 投递器实例。
// NewDispatcher constructs a webhook Dispatcher with sensible timeout and retry defaults.
func NewDispatcher(client *http.Client, retry RetryConfig) *Dispatcher {
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	if retry.MaxRetries < 0 {
		retry.MaxRetries = 0
	}
	if retry.BaseDelay <= 0 {
		retry.BaseDelay = 200 * time.Millisecond
	}
	if retry.MaxDelay <= 0 {
		retry.MaxDelay = 5 * time.Second
	}
	return &Dispatcher{client: client, retry: retry}
}

// ComputeSignature 使用 HMAC-SHA256 对原始请求体计算签名并返回 sha256=<hex> 字符串。
// ComputeSignature computes the HMAC-SHA256 digest of body formatted as sha256=<hex>.
func ComputeSignature(secret, body []byte) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// Dispatch 向目标端点 POST 签名后的 JSON 载荷；遇到网络错误、429 或 5xx 自动退避重试并尊重 ctx 取消。
// Dispatch POSTs a signed JSON payload, retrying on network errors, 429, and 5xx with ctx-aware backoff.
func (d *Dispatcher) Dispatch(ctx context.Context, target Target, payload []byte) DeliveryResult {
	if target.URL == "" {
		return DeliveryResult{Err: fmt.Errorf("empty webhook target url")}
	}
	sig := ""
	if len(target.Secret) > 0 {
		sig = ComputeSignature(target.Secret, payload)
	}

	delay := d.retry.BaseDelay
	var res DeliveryResult
	for attempt := 0; attempt <= d.retry.MaxRetries; attempt++ {
		if err := ctx.Err(); err != nil {
			res.Err = err
			return res
		}
		res.Attempts = attempt + 1
		code, retryable, err := d.sendOnce(ctx, target, payload, sig)
		res.StatusCode = code
		res.Err = err
		if err == nil {
			return res
		}
		if !retryable || attempt == d.retry.MaxRetries {
			return res
		}

		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			res.Err = ctx.Err()
			return res
		case <-timer.C:
		}
		delay *= 2
		if delay > d.retry.MaxDelay {
			delay = d.retry.MaxDelay
		}
	}
	return res
}

// sendOnce 执行单次 HTTP POST 请求并判断错误是否值得退避重试。
// sendOnce executes one HTTP POST attempt and indicates whether a failure is retryable.
func (d *Dispatcher) sendOnce(ctx context.Context, target Target, payload []byte, signature string) (int, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target.URL, bytes.NewReader(payload))
	if err != nil {
		return 0, false, err
	}
	req.Header.Set("Content-Type", "application/json")
	if signature != "" {
		req.Header.Set(SignatureHeader, signature)
	}
	if target.EventID != "" {
		req.Header.Set("X-Indexer-Event-Id", target.EventID)
	}

	resp, err := d.client.Do(req)
	if err != nil {
		return 0, true, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return resp.StatusCode, false, nil
	}
	// 仅对限流 429 与服务端 5xx 进行重试，其余 4xx 视为配置/载荷错误直接失败。
	// Retry only on HTTP 429 and 5xx; fail fast on other 4xx client errors.
	retryable := resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500
	return resp.StatusCode, retryable, fmt.Errorf("webhook returned http %d", resp.StatusCode)
}
