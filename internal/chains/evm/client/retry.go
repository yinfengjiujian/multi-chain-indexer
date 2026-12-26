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
	if errors.Is(err, coreerrors.ErrHistoryPruned) || errors.Is(err, coreerrors.ErrRangeTooLarge) || errors.Is(err, coreerrors.ErrRetryable) {
		return err
	}

	// 优先识别 EIP-4444 等节点裁剪历史错误，避免在同节点无意义退避重试或二分拆批。
	// Detect EIP-4444 and pruned-history failures first so callers fail over or halt immediately without futile retries.
	if isHistoryPrunedError(err) {
		return fmt.Errorf("%w: %v", coreerrors.ErrHistoryPruned, err)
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

// rpcCodedError 匹配 go-ethereum rpc.Error 等携带 JSON-RPC 错误码的错误类型。
// rpcCodedError matches JSON-RPC error implementations exposing an integer ErrorCode method.
type rpcCodedError interface {
	ErrorCode() int
}

// isHistoryPrunedError 判断错误是否属于节点已裁剪历史区块/日志/状态（如 EIP-4444 错误码 4444）。
// isHistoryPrunedError reports whether err indicates historical block/log/state data was pruned by the RPC node.
func isHistoryPrunedError(err error) bool {
	var coded rpcCodedError
	if errors.As(err, &coded) && coded.ErrorCode() == 4444 {
		return true
	}
	msg := strings.ToLower(err.Error())
	prunedMarkers := []string{
		"pruned history",
		"history unavailable",
		"eip-4444",
		"missing trie node",
		"state has been pruned",
		"historical state",
	}
	for _, m := range prunedMarkers {
		if strings.Contains(msg, m) {
			return true
		}
	}
	return false
}

// isNodePolicyRestricted 判断错误是否为节点策略限制（如 publicnode 的 -32701 要求传 address），适合切换到备用节点。
// isNodePolicyRestricted reports whether err reflects a per-node policy restriction suited for failover to another endpoint.
func isNodePolicyRestricted(err error) bool {
	if err == nil {
		return false
	}
	var coded rpcCodedError
	if errors.As(err, &coded) && coded.ErrorCode() == -32701 {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "please specify an address") || strings.Contains(msg, "-32701")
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
	// 最多执行 1 次初始调用 + cfg.MaxRetries 次退避重试。
	// Run 1 initial attempt plus up to cfg.MaxRetries backoff retries.
	for attempt := 0; attempt <= cfg.MaxRetries; attempt++ {
		// 每次重试前先检查外部上下文是否已取消（如 Ctrl+C 或超时）。
		// Stop immediately if the parent context has been canceled or timed out.
		if err := ctx.Err(); err != nil {
			return err
		}
		// 执行真实 RPC 回调并归类错误类型（Retryable / RangeTooLarge / 普通错误）。
		// Invoke fn and classify the error (Retryable, RangeTooLarge, or fatal).
		err := ClassifyRPCError(fn(ctx))
		if err == nil {
			return nil
		}
		lastErr = err
		// 非可重试错误（如 ErrRangeTooLarge）或已达最大次数时立刻返回，绝不空等。
		// Return immediately on non-retryable errors or when max retries are exhausted.
		if !errors.Is(err, coreerrors.ErrRetryable) || attempt == cfg.MaxRetries {
			return err
		}

		// 计算带抖动的退避等待时间；select 保证等待期间也能被 ctx.Done() 立即打断。
		// Wait with jittered backoff using select so ctx cancellation interrupts the sleep immediately.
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
