package postgres

import (
	"context"
	"fmt"
	"strings"

	coreerrors "github.com/yinfengjiujian/multi-chain-indexer/internal/core/errors"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/ports"
)

// 编译期断言，确保 IngestPostgresStore 实现 ports.GapStore 接口。
// Compile-time check ensuring IngestPostgresStore implements ports.GapStore.
var _ ports.GapStore = (*IngestPostgresStore)(nil)

// RecordSyncGap 幂等登记同步缺口区间；若与现有 open 缺口相邻或重叠则自动合并为单条连续记录。
// RecordSyncGap idempotently inserts a sync gap, coalescing adjacent or overlapping open gaps into one row.
func (p *IngestPostgresStore) RecordSyncGap(ctx context.Context, gap model.SyncGap) (model.SyncGap, error) {
	if gap.FromHeight > gap.ToHeight {
		return model.SyncGap{}, fmt.Errorf("invalid gap range: %d > %d", gap.FromHeight, gap.ToHeight)
	}
	status := gap.Status
	if status == "" {
		status = model.GapStatusOpen
	}
	reason := strings.TrimSpace(gap.Reason)

	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return model.SyncGap{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	mergedFrom := int64(gap.FromHeight)
	mergedTo := int64(gap.ToHeight)
	var overlapIDs []int64

	// 查询所有与 [from-1, to+1] 相交的 open 缺口（仅在 status=open 时合并，避免改动已解决/忽略记录）。
	// Find open gaps adjacent or overlapping [from, to] so consecutive pruned batches collapse into one row.
	if status == model.GapStatusOpen {
		lowBound := int64(gap.FromHeight)
		if lowBound > 0 {
			lowBound--
		}
		rows, err := tx.Query(ctx,
			`SELECT id, from_height, to_height
			 FROM sync_gap
			 WHERE chain_network_id = $1
			   AND status = 'open'
			   AND from_height <= $3
			   AND to_height >= $2
			 FOR UPDATE`,
			int64(gap.ChainNetworkID), lowBound, int64(gap.ToHeight)+1,
		)
		if err != nil {
			return model.SyncGap{}, fmt.Errorf("query overlapping sync gaps: %w", err)
		}
		for rows.Next() {
			var id, f, t int64
			if err := rows.Scan(&id, &f, &t); err != nil {
				rows.Close()
				return model.SyncGap{}, err
			}
			overlapIDs = append(overlapIDs, id)
			if f < mergedFrom {
				mergedFrom = f
			}
			if t > mergedTo {
				mergedTo = t
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return model.SyncGap{}, err
		}
	}

	if len(overlapIDs) > 0 {
		primaryID := overlapIDs[0]
		if len(overlapIDs) > 1 {
			if _, err := tx.Exec(ctx,
				`DELETE FROM sync_gap WHERE id = ANY($1)`,
				overlapIDs[1:],
			); err != nil {
				return model.SyncGap{}, fmt.Errorf("delete merged sync gaps: %w", err)
			}
		}
		var out model.SyncGap
		var netID, fH, tH int64
		var st string
		err := tx.QueryRow(ctx,
			`UPDATE sync_gap
			 SET from_height = $2, to_height = $3, reason = CASE WHEN $4 <> '' THEN $4 ELSE reason END, updated_at = NOW()
			 WHERE id = $1
			 RETURNING id, chain_network_id, from_height, to_height, reason, status, backfill_job_id, created_at, updated_at`,
			primaryID, mergedFrom, mergedTo, reason,
		).Scan(&out.ID, &netID, &fH, &tH, &out.Reason, &st, &out.BackfillJobID, &out.CreatedAt, &out.UpdatedAt)
		if err != nil {
			return model.SyncGap{}, fmt.Errorf("update coalesced sync gap: %w", err)
		}
		out.ChainNetworkID = uint64(netID)
		out.FromHeight = uint64(fH)
		out.ToHeight = uint64(tH)
		out.Status = model.GapStatus(st)
		if err := tx.Commit(ctx); err != nil {
			return model.SyncGap{}, err
		}
		return out, nil
	}

	var out model.SyncGap
	var netID, fH, tH int64
	var st string
	err = tx.QueryRow(ctx,
		`INSERT INTO sync_gap (chain_network_id, from_height, to_height, reason, status, backfill_job_id, updated_at)
		 VALUES ($1, $2, $3, $4, $5, $6, NOW())
		 ON CONFLICT (chain_network_id, from_height, to_height) DO UPDATE
		 SET reason = CASE WHEN EXCLUDED.reason <> '' THEN EXCLUDED.reason ELSE sync_gap.reason END,
		     updated_at = NOW()
		 RETURNING id, chain_network_id, from_height, to_height, reason, status, backfill_job_id, created_at, updated_at`,
		int64(gap.ChainNetworkID), mergedFrom, mergedTo, reason, string(status), gap.BackfillJobID,
	).Scan(&out.ID, &netID, &fH, &tH, &out.Reason, &st, &out.BackfillJobID, &out.CreatedAt, &out.UpdatedAt)
	if err != nil {
		return model.SyncGap{}, fmt.Errorf("insert sync gap: %w", err)
	}
	out.ChainNetworkID = uint64(netID)
	out.FromHeight = uint64(fH)
	out.ToHeight = uint64(tH)
	out.Status = model.GapStatus(st)
	if err := tx.Commit(ctx); err != nil {
		return model.SyncGap{}, err
	}
	return out, nil
}

// ListSyncGaps 查询指定链网络的同步缺口列表（按 from_height 倒序，支持状态过滤）。
// ListSyncGaps lists sync gaps ordered by from_height DESC with optional status filtering.
func (p *IngestPostgresStore) ListSyncGaps(ctx context.Context, chainNetworkID uint64, status string, limit int) ([]model.SyncGap, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	conds := []string{"chain_network_id = $1"}
	args := []any{int64(chainNetworkID)}
	if s := strings.TrimSpace(status); s != "" {
		args = append(args, s)
		conds = append(conds, fmt.Sprintf("status = $%d", len(args)))
	}
	args = append(args, limit)
	query := fmt.Sprintf(
		`SELECT id, chain_network_id, from_height, to_height, reason, status, backfill_job_id, created_at, updated_at
		 FROM sync_gap
		 WHERE %s
		 ORDER BY from_height DESC, id DESC
		 LIMIT $%d`,
		strings.Join(conds, " AND "), len(args),
	)
	rows, err := p.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []model.SyncGap
	for rows.Next() {
		var g model.SyncGap
		var netID, fH, tH int64
		var st string
		if err := rows.Scan(&g.ID, &netID, &fH, &tH, &g.Reason, &st, &g.BackfillJobID, &g.CreatedAt, &g.UpdatedAt); err != nil {
			return nil, err
		}
		g.ChainNetworkID = uint64(netID)
		g.FromHeight = uint64(fH)
		g.ToHeight = uint64(tH)
		g.Status = model.GapStatus(st)
		out = append(out, g)
	}
	return out, rows.Err()
}

// UpdateSyncGapStatus 更新指定缺口记录的状态与可选关联回填任务 ID。
// UpdateSyncGapStatus updates status and optional backfill_job_id for a sync gap row.
func (p *IngestPostgresStore) UpdateSyncGapStatus(ctx context.Context, chainNetworkID uint64, id int64, status model.GapStatus, backfillJobID *int64) error {
	tag, err := p.pool.Exec(ctx,
		`UPDATE sync_gap
		 SET status = $3,
		     backfill_job_id = COALESCE($4, backfill_job_id),
		     updated_at = NOW()
		 WHERE chain_network_id = $1 AND id = $2`,
		int64(chainNetworkID), id, string(status), backfillJobID,
	)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return coreerrors.ErrNotFound
	}
	return nil
}
