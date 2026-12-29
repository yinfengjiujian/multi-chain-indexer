package webhook

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"time"
)

const (
	// StatusPending 表示等待首次投递。
	// StatusPending indicates a delivery awaiting its first attempt.
	StatusPending = "pending"
	// StatusRetrying 表示临时失败，等待 next_retry_at 到期后重试。
	// StatusRetrying indicates a temporary failure queued for retry at next_retry_at.
	StatusRetrying = "retrying"
	// StatusDelivered 表示已收到 2xx 成功响应。
	// StatusDelivered indicates a delivery acknowledged with HTTP 2xx.
	StatusDelivered = "delivered"
	// StatusFailed 表示不可重试错误或超过最大重试次数，终止投递。
	// StatusFailed indicates a terminal failure (non-retryable 4xx or max attempts exhausted).
	StatusFailed = "failed"
)

// DueDelivery 描述从 webhook_delivery 联表取出的待投递记录。
// DueDelivery represents a due webhook delivery loaded alongside its endpoint config.
type DueDelivery struct {
	// webhook_delivery 主键 ID。
	// Delivery row primary key ID.
	ID int64
	// 回调目标 URL。
	// Destination endpoint URL.
	EndpointURL string
	// HMAC 签名密钥所在的环境变量名。
	// Env var name holding the signing secret.
	SecretEnvKey string
	// 供下游幂等去重的事件 ID。
	// Idempotent event ID.
	EventID string
	// 待发送的 JSON 载荷字节。
	// JSON payload bytes.
	Payload []byte
	// 已尝试投递次数。
	// Previous attempt count.
	AttemptCount int
}

// DeliveryOutcome 记录单次投递尝试后需写回数据库的终态或重试调度信息。
// DeliveryOutcome captures the persisted outcome and optional next retry time for a delivery attempt.
type DeliveryOutcome struct {
	// 目标状态（delivered / retrying / failed）。
	// Resulting delivery status.
	Status string
	// 更新后的累计尝试次数。
	// Updated attempt counter.
	AttemptCount int
	// 本次收到的 HTTP 状态码。
	// Observed HTTP status code.
	HTTPStatus int
	// 失败原因摘要（成功为空）。
	// Error summary if failed.
	LastError string
	// 下次重试时间（非 retrying 时为空）。
	// Next scheduled retry timestamp.
	NextRetryAt *time.Time
}

// DeliveryStore 抽象数据库投递队列读写契约（保持重启不丢失）。
// DeliveryStore abstracts the persistent webhook delivery queue storage contract.
type DeliveryStore interface {
	ListDueDeliveries(ctx context.Context, chainNetworkID uint64, limit int) ([]DueDelivery, error)
	BeginWebhookDispatch(ctx context.Context, id int64) (bool, error)
	MarkDeliveryResult(ctx context.Context, id int64, outcome DeliveryOutcome) error
}

// WorkerOptions 配置持久化 Webhook 投递 Worker 的轮询与退避策略。
// WorkerOptions configures polling cadence, batch limits, and retry backoff for webhook.Worker.
type WorkerOptions struct {
	// 所属链网络 ID。
	// Owning chain network ID.
	ChainNetworkID uint64
	// 扫描到期投递记录的轮询间隔。
	// Polling interval.
	Interval time.Duration
	// 单轮最多投递条数。
	// Max deliveries processed per tick.
	BatchSize int
	// 单条投递最大尝试次数（超过后标 failed）。
	// Max attempts before marking failed.
	MaxAttempts int
	// 首次退避间隔。
	// Initial backoff delay.
	BaseBackoff time.Duration
	// 退避上限间隔。
	// Max backoff cap.
	MaxBackoff time.Duration
	// 环境变量密钥查找函数（默认 os.Getenv，单测可注入）。
	// Secret lookup function defaulting to os.Getenv.
	SecretLookup func(envKey string) string
	// 结构化日志记录器。
	// Structured logger.
	Logger *slog.Logger
	// 成功投递数量回调（用于 Prometheus 指标）。
	// Optional metrics callback on successful deliveries.
	OnDelivered func(count uint64)
}

// Worker 从数据库投递表读取到期记录，按环境变量引用解析 HMAC 密钥并投递重试。
// Worker polls due rows from the DB delivery queue, resolves secrets via env refs, and dispatches signed HTTP POSTs.
type Worker struct {
	// 单次 HTTP 签名投递器。
	// Underlying signed HTTP dispatcher.
	dispatcher *Dispatcher
	// 持久化队列存储接口。
	// Persistent delivery queue store.
	store DeliveryStore
	// Worker 运行参数配置。
	// Worker options.
	opts WorkerOptions
}

// NewWorker 创建可优雅停机的持久化 Webhook 投递 Worker。
// NewWorker constructs a DB-backed webhook delivery worker with graceful shutdown support.
func NewWorker(dispatcher *Dispatcher, store DeliveryStore, opts WorkerOptions) *Worker {
	if dispatcher == nil {
		// 单次 Worker 调度仅尝试 1 次 HTTP；重试间隔由数据库 next_retry_at 持久化管理，进程重启不丢失。
		// Perform one HTTP attempt per tick; retries and backoff persist via DB next_retry_at.
		dispatcher = NewDispatcher(nil, RetryConfig{MaxRetries: 0})
	}
	if opts.Interval <= 0 {
		opts.Interval = 5 * time.Second
	}
	if opts.BatchSize <= 0 {
		opts.BatchSize = 20
	}
	if opts.MaxAttempts <= 0 {
		opts.MaxAttempts = 5
	}
	if opts.BaseBackoff <= 0 {
		opts.BaseBackoff = 10 * time.Second
	}
	if opts.MaxBackoff <= 0 {
		opts.MaxBackoff = time.Hour
	}
	if opts.SecretLookup == nil {
		opts.SecretLookup = os.Getenv
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	return &Worker{
		dispatcher: dispatcher,
		store:      store,
		opts:       opts,
	}
}

// RunOnce 拉取并投递一批到期 Webhook，返回成功投递数。
// RunOnce processes one batch of due webhook deliveries and returns the count delivered.
func (w *Worker) RunOnce(ctx context.Context) (int, error) {
	if w.store == nil {
		return 0, nil
	}
	items, err := w.store.ListDueDeliveries(ctx, w.opts.ChainNetworkID, w.opts.BatchSize)
	if err != nil {
		return 0, err
	}
	delivered := 0
	for _, item := range items {
		if err := ctx.Err(); err != nil {
			return delivered, err
		}
		var secret []byte
		if item.SecretEnvKey != "" {
			if raw := w.opts.SecretLookup(item.SecretEnvKey); raw != "" {
				secret = []byte(raw)
			}
		}
		active, err := w.store.BeginWebhookDispatch(ctx, item.ID)
		if err != nil {
			return delivered, err
		}
		if !active {
			continue
		}
		res := w.dispatcher.Dispatch(ctx, Target{
			URL:     item.EndpointURL,
			Secret:  secret,
			EventID: item.EventID,
		}, item.Payload)

		attempt := item.AttemptCount + 1
		outcome := DeliveryOutcome{
			AttemptCount: attempt,
			HTTPStatus:   res.StatusCode,
		}
		if res.Err == nil {
			outcome.Status = StatusDelivered
			delivered++
		} else {
			outcome.LastError = res.Err.Error()
			retryable := res.StatusCode == 0 || res.StatusCode == http.StatusTooManyRequests || res.StatusCode >= 500
			if retryable && attempt < w.opts.MaxAttempts {
				next := time.Now().Add(w.backoffFor(attempt))
				outcome.Status = StatusRetrying
				outcome.NextRetryAt = &next
			} else {
				outcome.Status = StatusFailed
			}
		}
		if err := w.store.MarkDeliveryResult(ctx, item.ID, outcome); err != nil {
			w.opts.Logger.Warn("failed to persist webhook delivery result",
				"deliveryID", item.ID,
				"status", outcome.Status,
				"err", err,
			)
		}
	}
	if delivered > 0 && w.opts.OnDelivered != nil {
		w.opts.OnDelivered(uint64(delivered))
	}
	return delivered, nil
}

// Run 持续轮询并投递到期 Webhook，直到 ctx 取消。
// Run polls and dispatches due deliveries until ctx is canceled.
func (w *Worker) Run(ctx context.Context) error {
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if _, err := w.RunOnce(ctx); err != nil && ctx.Err() == nil {
			w.opts.Logger.Warn("webhook worker cycle failed", "networkID", w.opts.ChainNetworkID, "err", err)
		}
		timer := time.NewTimer(w.opts.Interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

// backoffFor 按尝试次数计算指数退避延迟并限制上限。
// backoffFor computes capped exponential backoff for the given attempt number.
func (w *Worker) backoffFor(attempt int) time.Duration {
	delay := w.opts.BaseBackoff
	for i := 1; i < attempt; i++ {
		if delay >= w.opts.MaxBackoff/2 {
			return w.opts.MaxBackoff
		}
		delay *= 2
	}
	if delay > w.opts.MaxBackoff {
		return w.opts.MaxBackoff
	}
	return delay
}
