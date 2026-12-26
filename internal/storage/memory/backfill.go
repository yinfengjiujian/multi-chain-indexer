package memory

import (
	"context"
	"strings"
	"time"

	coreerrors "github.com/yinfengjiujian/multi-chain-indexer/internal/core/errors"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/ports"
)

// 编译期断言，确保 IngestMemoryStore 实现 ports.BackfillStore 接口。
// Compile-time check ensuring IngestMemoryStore satisfies ports.BackfillStore.
var _ ports.BackfillStore = (*IngestMemoryStore)(nil)

// CreateBackfillJob 在内存中新增一条 pending 历史回填任务。
// CreateBackfillJob inserts a new pending backfill job in memory.
func (m *IngestMemoryStore) CreateBackfillJob(_ context.Context, job model.BackfillJob) (model.BackfillJob, error) {
	now := time.Now().UTC()
	m.mu.Lock()
	defer m.mu.Unlock()
	if strings.TrimSpace(job.TaskKey) == "" {
		job.TaskKey = "backfill"
	}
	job.ID = m.nextAdminID
	m.nextAdminID++
	job.Status = model.BackfillStatusPending
	job.CreatedAt = now
	job.UpdatedAt = now
	if job.Addresses == nil {
		job.Addresses = []string{}
	}
	if job.Categories == nil {
		job.Categories = []string{}
	}
	m.backfillJobs = append(m.backfillJobs, job)
	return job, nil
}

// GetBackfillJob 按网络和 ID 读取回填任务。
// GetBackfillJob returns a copy of a backfill job by network and ID.
func (m *IngestMemoryStore) GetBackfillJob(_ context.Context, chainNetworkID uint64, id int64) (model.BackfillJob, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, j := range m.backfillJobs {
		if j.ChainNetworkID == chainNetworkID && j.ID == id {
			return j, nil
		}
	}
	return model.BackfillJob{}, coreerrors.ErrNotFound
}

// ListBackfillJobs 按模式与状态筛选内存回填任务列表（倒序）。
// ListBackfillJobs lists in-memory backfill jobs in descending ID order.
func (m *IngestMemoryStore) ListBackfillJobs(_ context.Context, chainNetworkID uint64, mode, status string, limit int) ([]model.BackfillJob, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []model.BackfillJob
	for i := len(m.backfillJobs) - 1; i >= 0; i-- {
		j := m.backfillJobs[i]
		if j.ChainNetworkID != chainNetworkID {
			continue
		}
		if mode != "" && string(j.Mode) != mode {
			continue
		}
		if status != "" && string(j.Status) != status {
			continue
		}
		out = append(out, j)
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

// ClaimNextBackfillJob 取出最早一条 pending/running 回填任务并标记 running。
// ClaimNextBackfillJob claims the oldest pending or running job in memory.
func (m *IngestMemoryStore) ClaimNextBackfillJob(_ context.Context, chainNetworkID uint64) (*model.BackfillJob, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.backfillJobs {
		j := &m.backfillJobs[i]
		if j.ChainNetworkID == chainNetworkID && (j.Status == model.BackfillStatusPending || j.Status == model.BackfillStatusRunning) {
			j.Status = model.BackfillStatusRunning
			j.UpdatedAt = time.Now().UTC()
			cp := *j
			return &cp, nil
		}
	}
	return nil, nil
}

// UpdateBackfillProgress 更新内存回填任务进度（已取消任务保持 cancelled）。
// UpdateBackfillProgress updates progress unless the job is already cancelled.
func (m *IngestMemoryStore) UpdateBackfillProgress(_ context.Context, id int64, pr model.BackfillProgress) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.backfillJobs {
		j := &m.backfillJobs[i]
		if j.ID == id {
			if j.Status != model.BackfillStatusCancelled {
				j.Status = pr.Status
			}
			j.FromHeight = pr.FromHeight
			j.ToHeight = pr.ToHeight
			j.CurrentHeight = pr.CurrentHeight
			j.PageKey = pr.PageKey
			j.ScannedCount += pr.ScannedDelta
			j.InsertedCount += pr.InsertedDelta
			j.LastError = pr.LastError
			j.UpdatedAt = time.Now().UTC()
			return nil
		}
	}
	return coreerrors.ErrNotFound
}

// CancelBackfillJob 将待执行或运行中的任务标为 cancelled。
// CancelBackfillJob cancels a pending or running in-memory backfill job.
func (m *IngestMemoryStore) CancelBackfillJob(_ context.Context, chainNetworkID uint64, id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.backfillJobs {
		j := &m.backfillJobs[i]
		if j.ChainNetworkID == chainNetworkID && j.ID == id &&
			(j.Status == model.BackfillStatusPending || j.Status == model.BackfillStatusRunning) {
			j.Status = model.BackfillStatusCancelled
			j.UpdatedAt = time.Now().UTC()
			return nil
		}
	}
	return coreerrors.ErrNotFound
}
