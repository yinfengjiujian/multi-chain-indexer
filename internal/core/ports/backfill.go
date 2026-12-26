package ports

import (
	"context"

	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
)

// BackfillStore 定义历史回填任务管理与无游标幂等落库契约（PG 与 Memory 双实现对齐）。
// BackfillStore defines backfill job persistence and cursor-free idempotent batch writes.
type BackfillStore interface {
	// CreateBackfillJob 创建一条新的 pending 历史回填任务。
	// CreateBackfillJob inserts a new pending backfill job.
	CreateBackfillJob(ctx context.Context, job model.BackfillJob) (model.BackfillJob, error)
	// GetBackfillJob 按网络与 ID 读取单条回填任务（用于校验取消状态）。
	// GetBackfillJob loads a backfill job by network and ID.
	GetBackfillJob(ctx context.Context, chainNetworkID uint64, id int64) (model.BackfillJob, error)
	// ListBackfillJobs 查询指定网络的回填任务列表，支持按模式和状态筛选。
	// ListBackfillJobs returns backfill jobs with optional mode and status filters.
	ListBackfillJobs(ctx context.Context, chainNetworkID uint64, mode, status string, limit int) ([]model.BackfillJob, error)
	// ClaimNextBackfillJob 获取下一条待执行或未完成的回填任务（无任务时返回 nil, nil）。
	// ClaimNextBackfillJob picks the next pending or running backfill job, or (nil, nil) if none.
	ClaimNextBackfillJob(ctx context.Context, chainNetworkID uint64) (*model.BackfillJob, error)
	// UpdateBackfillProgress 持久化回填任务进度与状态（已取消任务不得覆盖回 running/completed）。
	// UpdateBackfillProgress updates progress and counters for a backfill job.
	UpdateBackfillProgress(ctx context.Context, id int64, progress model.BackfillProgress) error
	// CancelBackfillJob 将非终态任务标记为 cancelled。
	// CancelBackfillJob marks a pending or running job as cancelled.
	CancelBackfillJob(ctx context.Context, chainNetworkID uint64, id int64) error
	// SaveBackfillBatch 在单事务内幂等写入区块/交易/代币/转账，返回真实新增转账条数（不含去重跳过），且绝不修改主游标 indexer_cursor。
	// SaveBackfillBatch atomically persists backfill records and returns inserted transfer row count without touching indexer_cursor.
	SaveBackfillBatch(ctx context.Context, chainNetworkID uint64, blocks []model.RawBlock, commits []model.TaskCommit) (uint64, error)
}
