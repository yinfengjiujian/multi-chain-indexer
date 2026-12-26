package postgres

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	coreerrors "github.com/yinfengjiujian/multi-chain-indexer/internal/core/errors"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/ports"
)

// 编译期断言，确保 IngestPostgresStore 实现 ports.BackfillStore 接口。
// Compile-time check ensuring IngestPostgresStore satisfies ports.BackfillStore.
var _ ports.BackfillStore = (*IngestPostgresStore)(nil)

// CreateBackfillJob 创建一条新的 pending 历史回填任务。
// CreateBackfillJob inserts a new pending historical backfill job row.
func (p *IngestPostgresStore) CreateBackfillJob(ctx context.Context, job model.BackfillJob) (model.BackfillJob, error) {
	taskKey := strings.TrimSpace(job.TaskKey)
	if taskKey == "" {
		taskKey = "backfill"
	}
	addrs := normalizeAddrList(job.Addresses)
	cats := job.Categories
	if cats == nil {
		cats = []string{}
	}
	var out model.BackfillJob
	var netID, fromH, toH, curH, scanned, inserted int64
	var mode, status string
	err := p.pool.QueryRow(ctx,
		`INSERT INTO backfill_job
		 (chain_network_id, mode, task_key, addresses, categories, from_height, to_height,
		  from_time, to_time, current_height, page_key, status, updated_at)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,'pending',NOW())
		 RETURNING id, chain_network_id, mode, task_key, addresses, categories,
		           from_height, to_height, from_time, to_time, current_height,
		           page_key, status, scanned_count, inserted_count, last_error, created_at, updated_at`,
		int64(job.ChainNetworkID), string(job.Mode), taskKey, addrs, cats,
		int64(job.FromHeight), int64(job.ToHeight), job.FromTime, job.ToTime,
		int64(job.CurrentHeight), job.PageKey,
	).Scan(
		&out.ID, &netID, &mode, &out.TaskKey, &out.Addresses, &out.Categories,
		&fromH, &toH, &out.FromTime, &out.ToTime, &curH,
		&out.PageKey, &status, &scanned, &inserted, &out.LastError, &out.CreatedAt, &out.UpdatedAt,
	)
	if err != nil {
		return model.BackfillJob{}, err
	}
	hydrateBackfillJob(&out, netID, mode, status, fromH, toH, curH, scanned, inserted)
	return out, nil
}

// GetBackfillJob 读取指定链网络与 ID 的回填任务。
// GetBackfillJob loads a single backfill job by network and ID.
func (p *IngestPostgresStore) GetBackfillJob(ctx context.Context, chainNetworkID uint64, id int64) (model.BackfillJob, error) {
	var out model.BackfillJob
	var netID, fromH, toH, curH, scanned, inserted int64
	var mode, status string
	err := p.pool.QueryRow(ctx,
		`SELECT id, chain_network_id, mode, task_key, addresses, categories,
		        from_height, to_height, from_time, to_time, current_height,
		        page_key, status, scanned_count, inserted_count, last_error, created_at, updated_at
		 FROM backfill_job
		 WHERE chain_network_id = $1 AND id = $2`,
		int64(chainNetworkID), id,
	).Scan(
		&out.ID, &netID, &mode, &out.TaskKey, &out.Addresses, &out.Categories,
		&fromH, &toH, &out.FromTime, &out.ToTime, &curH,
		&out.PageKey, &status, &scanned, &inserted, &out.LastError, &out.CreatedAt, &out.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return model.BackfillJob{}, coreerrors.ErrNotFound
	}
	if err != nil {
		return model.BackfillJob{}, err
	}
	hydrateBackfillJob(&out, netID, mode, status, fromH, toH, curH, scanned, inserted)
	return out, nil
}

// ListBackfillJobs 查询指定链网络的回填任务列表（按 ID 倒序，支持按模式和状态筛选）。
// ListBackfillJobs lists backfill jobs in descending ID order with optional mode and status filters.
func (p *IngestPostgresStore) ListBackfillJobs(ctx context.Context, chainNetworkID uint64, mode, status string, limit int) ([]model.BackfillJob, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	conds := []string{"chain_network_id = $1"}
	args := []any{int64(chainNetworkID)}
	if m := strings.TrimSpace(mode); m != "" {
		args = append(args, m)
		conds = append(conds, fmt.Sprintf("mode = $%d", len(args)))
	}
	if s := strings.TrimSpace(status); s != "" {
		args = append(args, s)
		conds = append(conds, fmt.Sprintf("status = $%d", len(args)))
	}
	args = append(args, limit)
	query := fmt.Sprintf(
		`SELECT id, chain_network_id, mode, task_key, addresses, categories,
		        from_height, to_height, from_time, to_time, current_height,
		        page_key, status, scanned_count, inserted_count, last_error, created_at, updated_at
		 FROM backfill_job
		 WHERE %s
		 ORDER BY id DESC
		 LIMIT $%d`,
		strings.Join(conds, " AND "), len(args),
	)
	rows, err := p.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []model.BackfillJob
	for rows.Next() {
		var j model.BackfillJob
		var netID, fromH, toH, curH, scanned, inserted int64
		var m, s string
		if err := rows.Scan(
			&j.ID, &netID, &m, &j.TaskKey, &j.Addresses, &j.Categories,
			&fromH, &toH, &j.FromTime, &j.ToTime, &curH,
			&j.PageKey, &s, &scanned, &inserted, &j.LastError, &j.CreatedAt, &j.UpdatedAt,
		); err != nil {
			return nil, err
		}
		hydrateBackfillJob(&j, netID, m, s, fromH, toH, curH, scanned, inserted)
		out = append(out, j)
	}
	return out, rows.Err()
}

// ClaimNextBackfillJob 取回最早一条待执行或未完成的回填任务并置为 running。
// ClaimNextBackfillJob claims the oldest pending or running backfill job and marks it running.
func (p *IngestPostgresStore) ClaimNextBackfillJob(ctx context.Context, chainNetworkID uint64) (*model.BackfillJob, error) {
	var j model.BackfillJob
	var netID, fromH, toH, curH, scanned, inserted int64
	var m, s string
	err := p.pool.QueryRow(ctx,
		`UPDATE backfill_job
		 SET status = 'running', updated_at = NOW()
		 WHERE id = (
		     SELECT id FROM backfill_job
		     WHERE chain_network_id = $1 AND status IN ('pending', 'running')
		     ORDER BY id ASC
		     LIMIT 1
		 )
		 RETURNING id, chain_network_id, mode, task_key, addresses, categories,
		           from_height, to_height, from_time, to_time, current_height,
		           page_key, status, scanned_count, inserted_count, last_error, created_at, updated_at`,
		int64(chainNetworkID),
	).Scan(
		&j.ID, &netID, &m, &j.TaskKey, &j.Addresses, &j.Categories,
		&fromH, &toH, &j.FromTime, &j.ToTime, &curH,
		&j.PageKey, &s, &scanned, &inserted, &j.LastError, &j.CreatedAt, &j.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	hydrateBackfillJob(&j, netID, m, s, fromH, toH, curH, scanned, inserted)
	return &j, nil
}

// UpdateBackfillProgress 增量推进回填任务进度与状态（已取消任务保持 cancelled 不被覆盖）。
// UpdateBackfillProgress persists backfill progress unless the job has already been cancelled.
func (p *IngestPostgresStore) UpdateBackfillProgress(ctx context.Context, id int64, pr model.BackfillProgress) error {
	_, err := p.pool.Exec(ctx,
		`UPDATE backfill_job
		 SET status = CASE WHEN status = 'cancelled' THEN 'cancelled' ELSE $2 END,
		     from_height = $3,
		     to_height = $4,
		     current_height = $5,
		     page_key = $6,
		     scanned_count = scanned_count + $7,
		     inserted_count = inserted_count + $8,
		     last_error = $9,
		     updated_at = NOW()
		 WHERE id = $1`,
		id, string(pr.Status), int64(pr.FromHeight), int64(pr.ToHeight), int64(pr.CurrentHeight),
		pr.PageKey, int64(pr.ScannedDelta), int64(pr.InsertedDelta), pr.LastError,
	)
	return err
}

// CancelBackfillJob 将待执行或运行中的回填任务置为 cancelled。
// CancelBackfillJob cancels a non-terminal backfill job.
func (p *IngestPostgresStore) CancelBackfillJob(ctx context.Context, chainNetworkID uint64, id int64) error {
	tag, err := p.pool.Exec(ctx,
		`UPDATE backfill_job
		 SET status = 'cancelled', updated_at = NOW()
		 WHERE chain_network_id = $1 AND id = $2 AND status IN ('pending', 'running')`,
		int64(chainNetworkID), id,
	)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return coreerrors.ErrNotFound
	}
	return nil
}

// hydrateBackfillJob 统一转换整型与枚举字段并确保切片非 nil 以便 JSON 输出 []。
// hydrateBackfillJob populates typed fields and normalizes nil slices to empty arrays.
func hydrateBackfillJob(j *model.BackfillJob, netID int64, mode, status string, fromH, toH, curH, scanned, inserted int64) {
	j.ChainNetworkID = uint64(netID)
	j.Mode = model.BackfillMode(mode)
	j.Status = model.BackfillStatus(status)
	j.FromHeight = uint64(fromH)
	j.ToHeight = uint64(toH)
	j.CurrentHeight = uint64(curH)
	j.ScannedCount = uint64(scanned)
	j.InsertedCount = uint64(inserted)
	if j.Addresses == nil {
		j.Addresses = []string{}
	}
	if j.Categories == nil {
		j.Categories = []string{}
	}
}

// normalizeAddrList 对地址切片去重并归一化（0x 地址转小写，Base58 保留大小写）。
// normalizeAddrList deduplicates and normalizes address entries.
func normalizeAddrList(items []string) []string {
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, raw := range items {
		norm := normalizeAdminAddr(raw)
		if norm == "" {
			continue
		}
		if _, ok := seen[norm]; ok {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, norm)
	}
	return out
}
