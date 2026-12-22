package client

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"strings"
	"time"

	coreerrors "github.com/yinfengjiujian/multi-chain-indexer/internal/core/errors"
)

// RetryConfig 配置 RPC 指数退避重试参数。
// RetryConfig configures exponential backoff retry behavior for RPC calls.
type RetryConfig struct {
	MaxRetries int
	BaseDelay  time.Duration
	MaxDelay   time.Duration
}

// DefaultRetryConfig 返回适合公共或商业 EVM RPC 节点的保守退避参数。
// DefaultRetryConfig returns conservative backoff defaults for EVM RPC endpoints.
func DefaultRetryConfig() RetryConfig {
	return RetryConfig{
		MaxRetries: 3,
		BaseDelay:  200 * time.Millisecond,
		MaxDelay:   5 * time.Second,
	}
}

// ClassifyRPCError 将常见节点错误归类为 ErrRangeTooLarge 或 ErrRetryable，便于上层统一策略处理。
// ClassifyRPCError classifies common RPC failures into ErrRangeTooLarge or ErrRetryable for unified handling.
func ClassifyRPCError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) {
		return err
	}
	if errors.Is(err, coreerrors.ErrRangeTooLarge) || errors.Is(err, coreerrors.ErrRetryable) {
		return err
	}

	msg := strings.ToLower(err.Error())
	// 先识别区间/结果集超限，避免无意义的原范围重试。
	// Check range/result-limit errors before retryable ones so oversized queries bisect immediately.
	rangeMarkers := []string{
		"block range",
		"more than 10000 results",
		"too many results",
		"response size exceeded",
		"query returned more than",
		"exceed max results",
		"log response size",
	}
	for _, m := range rangeMarkers {
		if strings.Contains(msg, m) {
			return fmt.Errorf("%w: %v", coreerrors.ErrRangeTooLarge, err)
		}
	}

	var netErr net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()) {
		return fmt.Errorf("%w: %v", coreerrors.ErrRetryable, err)
	}
	retryMarkers := []string{
		"429",
		"too many requests",
		"rate limit",
		"502",
		"503",
		"504",
		"timeout",
		"eof",
		"connection reset",
		"temporarily unavailable",
	}
	for _, m := range retryMarkers {
		if strings.Contains(msg, m) {
			return fmt.Errorf("%w: %v", coreerrors.ErrRetryable, err)
		}
	}
	return err
}

// DoWithRetry 仅在错误被归类为 ErrRetryable 时按指数退避 + 随机抖动重试，且随时响应 ctx 取消。
// DoWithRetry retries fn with exponential backoff and jitter only on ErrRetryable errors while respecting ctx cancellation.
func DoWithRetry(ctx context.Context, cfg RetryConfig, fn func(context.Context) error) error {
	if cfg.BaseDelay <= 0 {
		cfg.BaseDelay = 200 * time.Millisecond
	}
	if cfg.MaxDelay <= 0 {
		cfg.MaxDelay = 5 * time.Second
	}

	var lastErr error
	for attempt := 0; attempt <= cfg.MaxRetries; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := ClassifyRPCError(fn(ctx))
		if err == nil {
			return nil
		}
		lastErr = err
		if !errors.Is(err, coreerrors.ErrRetryable) || attempt == cfg.MaxRetries {
			return err
		}

		delay := backoffDelay(cfg.BaseDelay, cfg.MaxDelay, attempt)
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	return lastErr
}

// backoffDelay 计算带 [0.5x, 1.0x) 抖动的指数退避等待时长，防止惊群重试。
// backoffDelay computes an exponential backoff duration with [0.5x, 1.0x) jitter to reduce thundering herds.
func backoffDelay(base, maxDelay time.Duration, attempt int) time.Duration {
	d := base << attempt
	if d > maxDelay || d <= 0 {
		d = maxDelay
	}
	half := d / 2
	if half <= 0 {
		return d
	}
	return half + time.Duration(rand.Int64N(int64(half)+1))
}
