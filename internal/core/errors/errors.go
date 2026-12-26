package errors

import "errors"

var (
	// ErrRetryable 表示临时性网络、RPC 限流或数据库抖动错误，调用方可按退避策略重试。
	// ErrRetryable indicates a transient network, RPC rate-limit, or database error safe to retry with backoff.
	ErrRetryable = errors.New("retryable error")

	// ErrRangeTooLarge 表示 RPC 拒绝了过大的区块范围或日志结果集，调用方应二分拆分范围后重试。
	// ErrRangeTooLarge indicates an RPC rejected an oversized block range or log result set; callers should bisect the range.
	ErrRangeTooLarge = errors.New("block range or result set too large")

	// ErrHistoryPruned 表示 RPC 节点已裁剪目标区块的历史日志或状态（如 EIP-4444），继续在同节点重试无意义。
	// ErrHistoryPruned indicates the RPC node no longer retains historical logs or state (e.g., EIP-4444); retrying the same node is futile.
	ErrHistoryPruned = errors.New("historical block data pruned by rpc node")

	// ErrFatalConfig 表示配置缺失、非法或存在环境隔离风险，启动阶段必须立即失败退出。
	// ErrFatalConfig indicates missing, invalid, or unsafe configuration that requires fail-fast exit at startup.
	ErrFatalConfig = errors.New("fatal configuration error")

	// ErrNetworkMismatch 表示节点返回的链 ID 或创世哈希与预期/库内记录不一致，禁止写入以防混库。
	// ErrNetworkMismatch indicates the RPC network identity does not match expected or stored metadata.
	ErrNetworkMismatch = errors.New("chain network identity mismatch")

	// ErrReorgTooDeep 表示检测到的分叉回滚深度超过安全阈值，拒绝自动删除历史数据并等待人工处理。
	// ErrReorgTooDeep indicates a detected reorg exceeds the configured maximum depth and automatic rollback is refused.
	ErrReorgTooDeep = errors.New("reorg depth exceeds safety limit")

	// ErrLockHeld 表示相同任务或游标的分布式锁已被其他实例持有，防止多实例双写。
	// ErrLockHeld indicates another instance already holds the lock for the same cursor, preventing duplicate writers.
	ErrLockHeld = errors.New("lock already held by another instance")

	// ErrNotFound 表示请求的资源记录不存在或不属于当前链网络。
	// ErrNotFound indicates the requested record does not exist or belongs to another network.
	ErrNotFound = errors.New("resource not found")
)
