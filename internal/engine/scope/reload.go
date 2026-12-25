package scope

import (
	"context"
	"fmt"
	"sync"
)

// AddressUpdate 描述 watched_address 表中的单条增量变更记录。
// AddressUpdate represents a single incremental change row from watched_address.
type AddressUpdate struct {
	// watched_address 主键 ID（用于增量游标推进）。
	// Primary key ID used as the reload cursor.
	ID uint64
	// 监听地址。
	// Watched address string.
	Address string
	// true 表示加入监听集合，false 表示移除。
	// True to add, false to remove from memory.
	Enabled bool
}

// AddressLoader 抽象按主键 ID 游标读取增量监听地址变更的数据源契约。
// AddressLoader abstracts loading incremental watched-address updates after a given row ID.
type AddressLoader interface {
	LoadAddressUpdatesSince(ctx context.Context, afterID uint64, limit int) ([]AddressUpdate, error)
}

// AddressReloader 按 id 游标增量热加载 watched_address 变更到内存 AddressScope，避免全表扫描。
// AddressReloader incrementally syncs watched_address changes into an AddressScope using an ID cursor.
type AddressReloader struct {
	// 目标内存监听地址集合。
	// Target in-memory AddressScope.
	scope *AddressScope
	// 增量数据读取接口。
	// Incremental loader backend.
	loader AddressLoader
	// 单轮最多拉取变更条数。
	// Max updates loaded per sync.
	limit int

	// 互斥锁，保护 SyncOnce 与 LastID 并发访问安全。
	// Mutex guarding lastID and sync cycles.
	mu sync.Mutex
	// 已成功同步到的最大 watched_address ID。
	// Highest watched_address ID applied so far.
	lastID uint64
}

// NewAddressReloader 创建监听地址增量热加载器。
// NewAddressReloader constructs an incremental watched-address reloader.
func NewAddressReloader(scope *AddressScope, loader AddressLoader, batchLimit int) (*AddressReloader, error) {
	if scope == nil {
		return nil, fmt.Errorf("address scope must not be nil")
	}
	if loader == nil {
		return nil, fmt.Errorf("address loader must not be nil")
	}
	if batchLimit <= 0 {
		batchLimit = 500
	}
	return &AddressReloader{
		scope:  scope,
		loader: loader,
		limit:  batchLimit,
	}, nil
}

// LastID 返回当前已成功同步到的最大 watched_address 主键 ID。
// LastID returns the highest watched_address ID applied so far.
func (r *AddressReloader) LastID() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.lastID
}

// SyncOnce 执行单轮增量同步：启用的地址加入内存集合，禁用的地址移除，返回本轮处理的变更条数。
// SyncOnce applies one incremental batch, adding enabled addresses and removing disabled ones.
func (r *AddressReloader) SyncOnce(ctx context.Context) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	updates, err := r.loader.LoadAddressUpdatesSince(ctx, r.lastID, r.limit)
	if err != nil {
		return 0, fmt.Errorf("load watched address updates after %d: %w", r.lastID, err)
	}
	if len(updates) == 0 {
		return 0, nil
	}

	nextID := r.lastID
	for _, u := range updates {
		if u.Enabled {
			r.scope.Add(u.Address)
		} else {
			r.scope.Remove(u.Address)
		}
		if u.ID > nextID {
			nextID = u.ID
		}
	}
	r.lastID = nextID
	return len(updates), nil
}
