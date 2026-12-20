package store

import (
	"context"
	"math/big"
	"sort"
	"strings"
	"sync"

	"github.com/yinfengjiujian/eth-event-indexer/internal/domain"
)

// transferKey 使用区块高度与日志序号组成转账事件的唯一主键。
// transferKey uniquely identifies a transfer event by block number and log index.
type transferKey struct {
	blockNumber uint64
	logIndex    uint
}

// MemoryStore 是面向单元测试与无数据库快速试跑的内存存储实现，语义与 PostgresStore 保持一致。
// MemoryStore is an in-memory store for unit tests and database-free dry runs, matching PostgresStore semantics.
type MemoryStore struct {
	mu        sync.RWMutex
	blocks    map[uint64]domain.Block
	transfers map[transferKey]domain.TransferEvent
	cursors   map[string]domain.SyncCursor
}

// NewMemoryStore 创建一个空的 MemoryStore。
// NewMemoryStore creates an empty MemoryStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		blocks:    make(map[uint64]domain.Block),
		transfers: make(map[transferKey]domain.TransferEvent),
		cursors:   make(map[string]domain.SyncCursor),
	}
}

// GetCursor 读取指定名称的同步游标副本；不存在时返回 (nil, nil)。
// GetCursor returns a copy of the sync cursor for the given name, or (nil, nil) if absent.
func (m *MemoryStore) GetCursor(_ context.Context, name string) (*domain.SyncCursor, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.cursors[name]
	if !ok {
		return nil, nil
	}
	cp := c
	return &cp, nil
}

// GetBlock 读取指定高度的区块摘要副本；不存在时返回 (nil, nil)。
// GetBlock returns a copy of the block summary at the given height, or (nil, nil) if absent.
func (m *MemoryStore) GetBlock(_ context.Context, number uint64) (*domain.Block, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	b, ok := m.blocks[number]
	if !ok {
		return nil, nil
	}
	cp := b
	return &cp, nil
}

// SaveBatch 幂等写入一批区块与转账事件，并更新对应游标进度。
// SaveBatch idempotently stores a batch of blocks and transfer events and updates the cursor.
func (m *MemoryStore) SaveBatch(_ context.Context, cursorName string, blocks []domain.Block, events []domain.TransferEvent, reorgDelta uint64) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	for _, b := range blocks {
		m.blocks[b.Number] = b
	}
	for _, ev := range events {
		k := transferKey{blockNumber: ev.BlockNumber, logIndex: ev.LogIndex}
		cp := ev
		if ev.Amount != nil {
			cp.Amount = new(big.Int).Set(ev.Amount)
			cp.AmountRaw = ev.Amount.String()
		}
		m.transfers[k] = cp
	}

	if len(blocks) > 0 {
		last := blocks[len(blocks)-1]
		cur := m.cursors[cursorName]
		cur.Name = cursorName
		cur.LastBlock = last.Number
		cur.LastHash = last.Hash
		cur.ReorgEvents += reorgDelta
		m.cursors[cursorName] = cur
	} else if reorgDelta > 0 {
		cur := m.cursors[cursorName]
		cur.Name = cursorName
		cur.ReorgEvents += reorgDelta
		m.cursors[cursorName] = cur
	}
	return nil
}

// RollbackFrom 删除高度 >= fromBlock 的区块与事件，递增 Reorg 计数并回退游标。
// RollbackFrom deletes blocks and events at height >= fromBlock, increments reorg count, and rewinds the cursor.
func (m *MemoryStore) RollbackFrom(_ context.Context, cursorName string, fromBlock uint64) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	for num := range m.blocks {
		if num >= fromBlock {
			delete(m.blocks, num)
		}
	}
	for k := range m.transfers {
		if k.blockNumber >= fromBlock {
			delete(m.transfers, k)
		}
	}

	cur := m.cursors[cursorName]
	cur.Name = cursorName
	cur.ReorgEvents++
	if fromBlock == 0 {
		delete(m.cursors, cursorName)
		return nil
	}
	prevNum := fromBlock - 1
	if prev, ok := m.blocks[prevNum]; ok {
		cur.LastBlock = prev.Number
		cur.LastHash = prev.Hash
		m.cursors[cursorName] = cur
	} else {
		delete(m.cursors, cursorName)
	}
	return nil
}

// ListTransfers 按筛选条件查询转账记录，并按区块高度和日志序号倒序分页返回。
// ListTransfers filters transfers and returns them paginated in descending block number and log index order.
func (m *MemoryStore) ListTransfers(_ context.Context, filter domain.TransferFilter) ([]domain.TransferEvent, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	addr := strings.ToLower(strings.TrimSpace(filter.Address))
	token := strings.ToLower(strings.TrimSpace(filter.Token))
	limit := filter.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	offset := filter.Offset
	if offset < 0 {
		offset = 0
	}

	matched := make([]domain.TransferEvent, 0)
	for _, ev := range m.transfers {
		if token != "" && strings.ToLower(ev.Token) != token {
			continue
		}
		if addr != "" && strings.ToLower(ev.From) != addr && strings.ToLower(ev.To) != addr {
			continue
		}
		matched = append(matched, ev)
	}

	sort.Slice(matched, func(i, j int) bool {
		if matched[i].BlockNumber != matched[j].BlockNumber {
			return matched[i].BlockNumber > matched[j].BlockNumber
		}
		return matched[i].LogIndex > matched[j].LogIndex
	})

	if offset >= len(matched) {
		return []domain.TransferEvent{}, nil
	}
	end := offset + limit
	if end > len(matched) {
		end = len(matched)
	}
	return matched[offset:end], nil
}

// Stats 返回当前内存存储中的总区块数和总转账事件数。
// Stats returns the total counts of stored blocks and transfer events.
func (m *MemoryStore) Stats(_ context.Context) (int64, int64, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return int64(len(m.blocks)), int64(len(m.transfers)), nil
}

// Close 为实现 domain.Store 接口的空操作。
// Close is a no-op to satisfy the domain.Store interface.
func (m *MemoryStore) Close() error { return nil }
