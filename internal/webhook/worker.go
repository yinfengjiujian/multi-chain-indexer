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
	ID           int64
	EndpointURL  string
	SecretEnvKey string
	EventID      string
	Payload      []byte
	AttemptCount int
}

// DeliveryOutcome 记录单次投递尝试后需写回数据库的终态或重试调度信息。
// DeliveryOutcome captures the persisted outcome and optional next retry time for a delivery attempt.
type DeliveryOutcome struct {
	Status       string
	AttemptCount int
	HTTPStatus   int
	LastError    string
	NextRetryAt  *time.Time
}

// DeliveryStore 抽象数据库投递队列读写契约（保持重启不丢失）。
// DeliveryStore abstracts the persistent webhook delivery queue storage contract.
type DeliveryStore interface {
	ListDueDeliveries(ctx context.Context, chainNetworkID uint64, limit int) ([]DueDelivery, error)
	MarkDeliveryResult(ctx context.Context, id int64, outcome DeliveryOutcome) error
}

// WorkerOptions 配置持久化 Webhook 投递 Worker 的轮询与退避策略。
// WorkerOptions configures polling cadence, batch limits, and retry backoff for webhook.Worker.
type WorkerOptions struct {
	ChainNetworkID uint64
	Interval       time.Duration
	BatchSize      int
	MaxAttempts    int
	BaseBackoff    time.Duration
	MaxBackoff     time.Duration
	SecretLookup   func(envKey string) string
	Logger         *slog.Logger
	OnDelivered    func(count uint64)
}

// Worker 从数据库投递表读取到期记录，按环境变量引用解析 HMAC 密钥并投递重试。
// Worker polls due rows from the DB delivery queue, resolves secrets via env refs, and dispatches signed HTTP POSTs.
type Worker struct {
	dispatcher *Dispatcher
	store      DeliveryStore
	opts       WorkerOptions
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
