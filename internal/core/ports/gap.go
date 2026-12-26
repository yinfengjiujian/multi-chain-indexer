package ports

import (
	"context"

	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
)

// GapStore 定义同步缺口（sync_gap）登记、合并与状态更新契约（PG 与 Memory 双实现对齐）。
// GapStore defines persistence operations for sync gaps aligned across PostgreSQL and memory stores.
type GapStore interface {
	// RecordSyncGap 幂等登记缺口区间；若与现有 open 缺口相邻或重叠则自动合并，避免按批产生海量碎片行。
	// RecordSyncGap idempotently records a gap, coalescing adjacent or overlapping open gaps.
	RecordSyncGap(ctx context.Context, gap model.SyncGap) (model.SyncGap, error)
	// ListSyncGaps 查询指定链网络的同步缺口列表（按 from_height 倒序，支持状态筛选）。
	// ListSyncGaps lists recorded sync gaps ordered by from_height DESC with optional status filtering.
	ListSyncGaps(ctx context.Context, chainNetworkID uint64, status string, limit int) ([]model.SyncGap, error)
	// UpdateSyncGapStatus 更新指定缺口的状态及可选关联回填任务 ID。
	// UpdateSyncGapStatus updates status and optional backfill_job_id for a gap record.
	UpdateSyncGapStatus(ctx context.Context, chainNetworkID uint64, id int64, status model.GapStatus, backfillJobID *int64) error
}
