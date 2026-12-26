package backfill

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
)

// HistoryQuery 描述跨链通用历史 API（Alchemy / TronGrid / Helius 等）的单页查询参数。
// HistoryQuery defines chain-agnostic pagination parameters for external history API providers.
type HistoryQuery struct {
	// 起始区块高度或 Slot（0 表示从创世起查）。
	// Start block height or slot (0 means genesis).
	FromBlock uint64
	// 结束区块高度或 Slot（0 表示最新）。
	// End block height or slot (0 means latest).
	ToBlock uint64
	// 按发起方地址筛选（与 ToAddr 二选一）。
	// Optional sender address filter.
	FromAddr string
	// 按接收方地址筛选（与 FromAddr 二选一）。
	// Optional recipient address filter.
	ToAddr string
	// 资产类别列表（如 external / internal / erc20 / erc721 / trc20 / spl）。
	// Requested asset categories.
	Categories []string
	// 上一页返回的通用分页游标（Alchemy pageKey / TronGrid fingerprint / Solana before）。
	// Provider-specific continuation cursor.
	PageKey string
}

// HistoryTransfer 描述跨链历史 API 返回的单条统一转账记录（解耦 engine 与具体链 SDK）。
// HistoryTransfer is the chain-agnostic representation of a historical transfer returned by a provider.
type HistoryTransfer struct {
	// 区块高度或 Solana Slot。
	// Block height or slot.
	BlockHeight uint64
	// 交易哈希或 Solana signature。
	// Transaction hash or signature.
	TxHash string
	// 归一化事件序号（EVM logIndex / "tx" / alc:*，TRON 事件序号，Solana instr:inner）。
	// Canonical event locator used for cross-task deduplication.
	EventIndex string
	// 转出方地址（EVM 小写；TRON/Solana 保留 Base58 大小写）。
	// Sender address normalized per chain rules.
	From string
	// 接收方地址（EVM 小写；TRON/Solana 保留 Base58 大小写）。
	// Recipient address normalized per chain rules.
	To string
	// 资产类别标签（external / internal / native / erc20 / erc721 / trc20 / spl）。
	// Asset category tag.
	Category string
	// 代币合约/Mint 地址（原生币统一为 "NATIVE"）。
	// Token contract/mint address or "NATIVE".
	TokenAddress string
	// 代币符号（可选，用于顺手回填 chain_token）。
	// Optional token symbol for metadata enrichment.
	Symbol string
	// 代币小数位数（可选）。
	// Optional token decimals.
	Decimals int
	// 最小单位精确大整数十进制字符串（严禁 float64）。
	// Exact base-unit amount encoded as a decimal string.
	AmountRaw string
	// 出块时间戳（Unix 秒）。
	// Block timestamp in Unix seconds.
	Timestamp uint64
}

// HistoryPage 封装历史 API 单页返回记录与下一页通用游标。
// HistoryPage holds one page of HistoryTransfer records and an optional continuation cursor.
type HistoryPage struct {
	// 本页标准化转账记录切片。
	// Transfers returned in this page.
	Transfers []HistoryTransfer
	// 下一页分页游标（为空表示当前方向已翻完）。
	// Continuation cursor (empty when exhausted).
	PageKey string
}

// HistoryProvider 定义跨链历史索引 API 插件契约（如 EVM Alchemy / TRON TronGrid / Solana Helius）。
// HistoryProvider defines a pluggable external history API contract across chains.
type HistoryProvider interface {
	// Name 返回提供方唯一标识，需与 backfill_job.mode 对应（如 "alchemy" / "trongrid" / "helius"）。
	// Name returns the unique provider mode key (e.g., "alchemy", "trongrid", "helius").
	Name() string
	// ChainType 返回该提供方所属的区块链家族类型。
	// ChainType returns the chain family served by this provider.
	ChainType() model.ChainType
	// FetchTransfers 按查询条件拉取单页历史转账记录。
	// FetchTransfers retrieves one page of historical transfers.
	FetchTransfers(ctx context.Context, q HistoryQuery) (HistoryPage, error)
}

// HistoryProviderRegistry 管理可插拔的跨链历史 API 提供方（对标 ChainRegistry / DecoderRegistry）。
// HistoryProviderRegistry manages pluggable HistoryProvider implementations by mode key.
type HistoryProviderRegistry struct {
	// 读写锁，保护提供方映射并发安全。
	// Read-write mutex guarding the providers map.
	mu sync.RWMutex
	// mode 名称 -> HistoryProvider 实现映射。
	// Map of provider mode key to implementation.
	providers map[string]HistoryProvider
}

// NewHistoryProviderRegistry 创建空的历史提供方注册表。
// NewHistoryProviderRegistry constructs an empty HistoryProviderRegistry.
func NewHistoryProviderRegistry() *HistoryProviderRegistry {
	return &HistoryProviderRegistry{providers: make(map[string]HistoryProvider)}
}

// Register 注册一个 HistoryProvider；空名称、空实例或重复注册返回错误。
// Register adds a HistoryProvider to the registry, rejecting empty or duplicate keys.
func (r *HistoryProviderRegistry) Register(p HistoryProvider) error {
	if p == nil {
		return fmt.Errorf("history provider must not be nil")
	}
	name := strings.ToLower(strings.TrimSpace(p.Name()))
	if name == "" {
		return fmt.Errorf("history provider name must not be empty")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.providers[name]; exists {
		return fmt.Errorf("history provider %q already registered", name)
	}
	r.providers[name] = p
	return nil
}

// Get 按 mode 名称查找已注册的历史提供方。
// Get returns the HistoryProvider matching mode key, if registered.
func (r *HistoryProviderRegistry) Get(mode string) (HistoryProvider, bool) {
	if r == nil {
		return nil, false
	}
	key := strings.ToLower(strings.TrimSpace(mode))
	r.mu.RLock()
	p, ok := r.providers[key]
	r.mu.RUnlock()
	return p, ok
}

// ListNames 返回已注册提供方名称（按字典序排序）。
// ListNames returns all registered provider keys in sorted order.
func (r *HistoryProviderRegistry) ListNames() []string {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.providers))
	for name := range r.providers {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}
