package memory

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	coreerrors "github.com/yinfengjiujian/multi-chain-indexer/internal/core/errors"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/ports"
)

// 编译期断言，确保 IngestMemoryStore 实现 ports.GapStore 接口。
// Compile-time check ensuring IngestMemoryStore implements ports.GapStore.
var _ ports.GapStore = (*IngestMemoryStore)(nil)

// RecordSyncGap 在内存中幂等登记缺口区间，并与相邻/重叠的 open 缺口自动合并。
// RecordSyncGap idempotently records a sync gap in memory and coalesces adjacent or overlapping open gaps.
func (m *IngestMemoryStore) RecordSyncGap(_ context.Context, gap model.SyncGap) (model.SyncGap, error) {
	if gap.FromHeight > gap.ToHeight {
		return model.SyncGap{}, fmt.Errorf("invalid gap range: %d > %d", gap.FromHeight, gap.ToHeight)
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	now := time.Now().UTC()
	status := gap.Status
	if status == "" {
		status = model.GapStatusOpen
	}
	reason := strings.TrimSpace(gap.Reason)
	mergedFrom := gap.FromHeight
	mergedTo := gap.ToHeight

	if status == model.GapStatusOpen {
		lowBound := gap.FromHeight
		if lowBound > 0 {
			lowBound--
		}
		primaryIdx := -1
		kept := make([]model.SyncGap, 0, len(m.syncGaps))
		for _, existing := range m.syncGaps {
			overlaps := existing.ChainNetworkID == gap.ChainNetworkID &&
				existing.Status == model.GapStatusOpen &&
				existing.FromHeight <= gap.ToHeight+1 &&
				existing.ToHeight >= lowBound
			if !overlaps {
				kept = append(kept, existing)
				continue
			}
			if existing.FromHeight < mergedFrom {
				mergedFrom = existing.FromHeight
			}
			if existing.ToHeight > mergedTo {
				mergedTo = existing.ToHeight
			}
			if primaryIdx == -1 {
				primaryIdx = len(kept)
				kept = append(kept, existing)
			}
		}
		if primaryIdx >= 0 {
			kept[primaryIdx].FromHeight = mergedFrom
			kept[primaryIdx].ToHeight = mergedTo
			if reason != "" {
				kept[primaryIdx].Reason = reason
			}
			kept[primaryIdx].UpdatedAt = now
			m.syncGaps = kept
			return kept[primaryIdx], nil
		}
	}

	for i := range m.syncGaps {
		existing := &m.syncGaps[i]
		if existing.ChainNetworkID == gap.ChainNetworkID && existing.FromHeight == mergedFrom && existing.ToHeight == mergedTo {
			if reason != "" {
				existing.Reason = reason
			}
			existing.UpdatedAt = now
			return *existing, nil
		}
	}

	rec := model.SyncGap{
		ID:             m.nextAdminID,
		ChainNetworkID: gap.ChainNetworkID,
		FromHeight:     mergedFrom,
		ToHeight:       mergedTo,
		Reason:         reason,
		Status:         status,
		BackfillJobID:  gap.BackfillJobID,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	m.nextAdminID++
	m.syncGaps = append(m.syncGaps, rec)
	return rec, nil
}

// ListSyncGaps 按 from_height 倒序返回指定网络的同步缺口列表。
// ListSyncGaps returns recorded sync gaps ordered by from_height DESC.
func (m *IngestMemoryStore) ListSyncGaps(_ context.Context, chainNetworkID uint64, status string, limit int) ([]model.SyncGap, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	m.mu.RLock()
	defer m.mu.RUnlock()

	filterStatus := strings.TrimSpace(status)
	var out []model.SyncGap
	for _, g := range m.syncGaps {
		if g.ChainNetworkID != chainNetworkID {
			continue
		}
		if filterStatus != "" && string(g.Status) != filterStatus {
			continue
		}
		out = append(out, g)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].FromHeight != out[j].FromHeight {
			return out[i].FromHeight > out[j].FromHeight
		}
		return out[i].ID > out[j].ID
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// UpdateSyncGapStatus 更新内存缺口记录状态与关联回填任务 ID。
// UpdateSyncGapStatus updates status and optional backfill job ID for a gap record in memory.
func (m *IngestMemoryStore) UpdateSyncGapStatus(_ context.Context, chainNetworkID uint64, id int64, status model.GapStatus, backfillJobID *int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.syncGaps {
		if m.syncGaps[i].ChainNetworkID == chainNetworkID && m.syncGaps[i].ID == id {
			m.syncGaps[i].Status = status
			if backfillJobID != nil {
				copied := *backfillJobID
				m.syncGaps[i].BackfillJobID = &copied
			}
			m.syncGaps[i].UpdatedAt = time.Now().UTC()
			return nil
		}
	}
	return coreerrors.ErrNotFound
}
