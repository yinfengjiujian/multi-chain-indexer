package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"sort"
	"strings"
	"sync"
	"time"

	coreerrors "github.com/yinfengjiujian/multi-chain-indexer/internal/core/errors"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/ports"
)

// 编译期断言，确保 IngestMemoryStore 完整实现 ports.IngestStore 与 ports.QueryStore 接口。
// Compile-time checks ensuring IngestMemoryStore implements ports.IngestStore and ports.QueryStore.
var (
	_ ports.IngestStore = (*IngestMemoryStore)(nil)
	_ ports.QueryStore  = (*IngestMemoryStore)(nil)
)

// ingestTransferKey 使用 (networkID, taskKey, txHash, eventIndex) 对内存事件幂等去重。
// ingestTransferKey uniquely identifies an ingested transfer record for idempotent deduplication.
type ingestTransferKey struct {
	networkID  uint64
	taskKey    string
	txHash     string
	eventIndex string
}

// ingestBlockKey 以 (networkID, height) 定位规范区块。
// ingestBlockKey uniquely locates a canonical block by (networkID, height).
type ingestBlockKey struct {
	networkID uint64
	height    uint64
}

// networkCursor 记录单链网络最新提交块进度及 Reorg 次数。
// networkCursor records the latest committed tip and reorg count for a chain network.
type networkCursor struct {
	height      uint64
	hash        string
	reorgEvents uint64
}

// IngestMemoryStore 提供与 IngestPostgresStore 同语义的 V2 多链内存存储实现。
// IngestMemoryStore provides an in-memory V2 multi-chain store matching IngestPostgresStore semantics.
type IngestMemoryStore struct {
	// 读写锁，保护全部内存表并发访问安全。
	// Read-write mutex guarding all in-memory maps and slices.
	mu sync.RWMutex
	// 自增网络 ID 计数器。
	// Next surrogate chain_network ID.
	nextNetID uint64
	// 自增转账行 ID 计数器（Keyset 游标第二键）。
	// Next monotonic transfer row ID.
	nextRowID int64
	// 网络名 -> 网络身份元数据映射。
	// Registered networks indexed by network key.
	networks map[string]networkMeta
	// "netID:taskKey" -> 任务配置快照映射。
	// Synced task specs keyed by "netID:taskKey".
	tasks map[string]model.TaskSpec
	// (netID, height) -> 规范区块摘要映射。
	// Canonical blocks keyed by (netID, height).
	blocks map[ingestBlockKey]model.RawBlock
	// netID -> 全链最新共同游标。
	// Network-level tip cursors.
	netCursors map[uint64]networkCursor
	// "netID:taskKey" -> 任务独立游标。
	// Per-task cursors keyed by "netID:taskKey".
	taskCursors map[string]networkCursor
	// "netID:tokenAddr" -> 代币元信息缓存。
	// Token metadata keyed by "netID:tokenAddr".
	tokens map[string]model.TokenMeta
	// 唯一键 -> 已落库转账记录（幂等去重）。
	// Deduplicated transfers indexed by composite key.
	transfers map[ingestTransferKey]model.StoredTransfer
	// 每条规范流水命中的任务集合。
	// Task memberships for each canonical transfer.
	transferTasks map[int64]map[string]struct{}
	// 按写入顺序保存的转账记录切片（供查询过滤与排序）。
	// Ordered slice of stored transfers for queries.
	transferRows []model.StoredTransfer

	// 管理后台记录（监听地址 / Webhook / 死信）自增 ID。
	// Next ID for admin records.
	nextAdminID int64
	// 内存监听地址表。
	// In-memory watched_address rows.
	watched []model.WatchedAddress
	// 内存 Webhook 端点表。
	// In-memory webhook_endpoint rows.
	endpoints []model.WebhookEndpoint
	// 内存 Webhook 投递记录表。
	// In-memory webhook_delivery rows.
	deliveries []model.WebhookDelivery
	// 内存死信队列表。
	// In-memory failed_events rows.
	failedEvts []model.FailedEvent
	// 内存历史回填任务表。
	// In-memory backfill_job rows.
	backfillJobs []model.BackfillJob
	// 内存同步缺口表。
	// In-memory sync_gap rows.
	syncGaps []model.SyncGap
}

// networkMeta 存储已注册网络身份，用于 EnsureNetwork 防混库校验。
// networkMeta stores registered network identity metadata for EnsureNetwork mismatch checks.
type networkMeta struct {
	id       uint64
	identity model.NetworkIdentity
}

// NewIngestMemoryStore 创建空的 IngestMemoryStore 实例。
// NewIngestMemoryStore creates an empty IngestMemoryStore instance.
func NewIngestMemoryStore() *IngestMemoryStore {
	return &IngestMemoryStore{
		nextNetID:     1,
		nextRowID:     1,
		networks:      make(map[string]networkMeta),
		tasks:         make(map[string]model.TaskSpec),
		blocks:        make(map[ingestBlockKey]model.RawBlock),
		netCursors:    make(map[uint64]networkCursor),
		taskCursors:   make(map[string]networkCursor),
		tokens:        make(map[string]model.TokenMeta),
		transfers:     make(map[ingestTransferKey]model.StoredTransfer),
		transferTasks: make(map[int64]map[string]struct{}),
		nextAdminID:   1,
	}
}

// EnsureNetwork 注册或校验链网络身份；若已存在但 chain_id/genesis_hash 不一致则返回 ErrNetworkMismatch。
// EnsureNetwork registers or verifies a network identity, returning ErrNetworkMismatch on conflict.
func (m *IngestMemoryStore) EnsureNetwork(_ context.Context, ident model.NetworkIdentity) (uint64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if existing, ok := m.networks[ident.Network]; ok {
		if existing.identity.NativeChainID != ident.NativeChainID {
			return 0, fmt.Errorf("%w: network %q chain_id mismatch (stored=%s actual=%s)",
				coreerrors.ErrNetworkMismatch, ident.Network, existing.identity.NativeChainID, ident.NativeChainID)
		}
		if existing.identity.GenesisHash != "" && ident.GenesisHash != "" &&
			!strings.EqualFold(existing.identity.GenesisHash, ident.GenesisHash) {
			return 0, fmt.Errorf("%w: network %q genesis_hash mismatch",
				coreerrors.ErrNetworkMismatch, ident.Network)
		}
		return existing.id, nil
	}
	id := m.nextNetID
	m.nextNetID++
	m.networks[ident.Network] = networkMeta{id: id, identity: ident}
	return id, nil
}

// SyncTasks 幂等写入或更新指定链网络的任务声明（与 IngestPostgresStore.SyncTasks 语义对齐）。
// SyncTasks idempotently upserts task declarations for the given network, matching PostgreSQL semantics.
func (m *IngestMemoryStore) SyncTasks(_ context.Context, chainNetworkID uint64, tasks []model.TaskSpec) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range tasks {
		key := fmt.Sprintf("%d:%s", chainNetworkID, t.TaskKey)
		m.tasks[key] = t
	}
	return nil
}

// GetNetworkCursor 读取指定链网络当前已提交的游标高度与哈希。
// GetNetworkCursor returns the committed tip height and hash for the given network.
func (m *IngestMemoryStore) GetNetworkCursor(_ context.Context, chainNetworkID uint64) (uint64, string, bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.netCursors[chainNetworkID]
	if !ok {
		return 0, "", false, nil
	}
	return c.height, c.hash, true, nil
}

// GetMountedCursor 仅在指定网络的挂载任务中选择最低已有游标。
// GetMountedCursor selects the lowest existing cursor among the mounted tasks on the network.
func (m *IngestMemoryStore) GetMountedCursor(_ context.Context, chainNetworkID uint64, taskKeys []string) (uint64, string, bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var lowest networkCursor
	var found bool
	for _, key := range taskKeys {
		cur, ok := m.taskCursors[fmt.Sprintf("%d:%s", chainNetworkID, key)]
		if ok && (!found || cur.height < lowest.height) {
			lowest, found = cur, true
		}
	}
	return lowest.height, lowest.hash, found, nil
}

// GetRawBlock 读取指定链网络与高度的区块副本；不存在时返回 (nil, nil)。
// GetRawBlock returns a copy of the stored block at (chainNetworkID, height), or (nil, nil) if absent.
func (m *IngestMemoryStore) GetRawBlock(_ context.Context, chainNetworkID uint64, height uint64) (*model.RawBlock, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	b, ok := m.blocks[ingestBlockKey{networkID: chainNetworkID, height: height}]
	if !ok {
		return nil, nil
	}
	cp := b
	return &cp, nil
}

// SaveIngestBatch 原子幂等写入区块、多任务解码转账记录及各自游标。
// SaveIngestBatch atomically and idempotently persists blocks, decoded records, and per-task cursors.
func (m *IngestMemoryStore) SaveIngestBatch(_ context.Context, chainNetworkID uint64, blocks []model.RawBlock, commits []model.TaskCommit) error {
	_, err := m.saveBatch(chainNetworkID, blocks, commits, true)
	return err
}

// SaveBackfillBatch 原子幂等写入回填数据并返回真实新增转账条数，绝不修改主游标。
// SaveBackfillBatch persists backfill data idempotently and returns inserted transfer row count without modifying live cursors.
func (m *IngestMemoryStore) SaveBackfillBatch(_ context.Context, chainNetworkID uint64, blocks []model.RawBlock, commits []model.TaskCommit) (uint64, error) {
	return m.saveBatch(chainNetworkID, blocks, commits, false)
}

// saveBatch 共用内存幂等写入逻辑，仅在 updateCursor=true 时推进网络与任务游标，并返回真实新增条数。
// saveBatch shares idempotent in-memory persistence, updating cursors only when updateCursor is true and returning inserted row count.
func (m *IngestMemoryStore) saveBatch(chainNetworkID uint64, blocks []model.RawBlock, commits []model.TaskCommit, updateCursor bool) (uint64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	for _, b := range blocks {
		m.blocks[ingestBlockKey{networkID: chainNetworkID, height: b.Height}] = b
	}
	if updateCursor && len(blocks) > 0 {
		last := blocks[len(blocks)-1]
		cur := m.netCursors[chainNetworkID]
		cur.height = last.Height
		cur.hash = last.Hash
		m.netCursors[chainNetworkID] = cur
	}

	chainType := m.chainTypeByIDLocked(chainNetworkID)
	var insertedCount uint64
	source := "live"
	if !updateCursor {
		source = "backfill"
	}

	for _, c := range commits {
		for _, rec := range c.Records {
			if rec.Transfer == nil {
				continue
			}
			k := ingestTransferKey{
				networkID:  chainNetworkID,
				taskKey:    c.TaskKey,
				txHash:     rec.Transfer.TxHash,
				eventIndex: rec.Transfer.EventIndex,
			}
			if _, exists := m.transfers[k]; exists {
				continue
			}
			// 转账位置跨任务唯一，不依赖实时与回填的写入顺序。
			// Transfer identity is shared across tasks regardless of live/backfill order.
			if id := m.duplicateTransferIDLocked(chainNetworkID, chainType, rec.Transfer); id != 0 {
				m.transferTasks[id][c.TaskKey] = struct{}{}
				continue
			}
			cp := *rec.Transfer
			if rec.Transfer.Amount != nil {
				cp.Amount = new(big.Int).Set(rec.Transfer.Amount)
			}
			row := model.StoredTransfer{ID: m.nextRowID, TaskKey: c.TaskKey, Transfer: cp}
			m.nextRowID++
			m.transfers[k] = row
			m.transferTasks[row.ID] = map[string]struct{}{c.TaskKey: {}}
			m.transferRows = append(m.transferRows, row)
			insertedCount++

			// 同步登记代币占位元信息，保持与 PostgreSQL chain_token 行为一致。
			// Register token placeholder metadata to match PostgreSQL chain_token behavior.
			tkKey := tokenMapKey(chainNetworkID, cp.TokenAddress)
			if _, ok := m.tokens[tkKey]; !ok {
				m.tokens[tkKey] = model.TokenMeta{
					ContractAddress: cp.TokenAddress,
					TokenType:       memoryTokenType(chainType, cp.TransferType),
				}
			}

			// 命中已启用监听地址时，自动为订阅了 transfer 的启用 Webhook 端点入队待投递记录。
			// Automatically enqueue pending webhook deliveries when a newly inserted transfer hits an enabled watched address.
			m.enqueueWebhookIfWatchedLocked(chainNetworkID, c.TaskKey, source, &cp, row.ID)
		}
		if updateCursor {
			tcKey := fmt.Sprintf("%d:%s", chainNetworkID, c.TaskKey)
			tc := m.taskCursors[tcKey]
			tc.height = c.LastBlock
			tc.hash = c.LastHash
			m.taskCursors[tcKey] = tc
		}
	}
	return insertedCount, nil
}

// enqueueWebhookIfWatchedLocked 在持有写锁时检查监听地址命中并幂等追加内存 webhook_delivery 记录。
// enqueueWebhookIfWatchedLocked checks watched addresses and idempotently appends pending webhook deliveries while holding m.mu.
func (m *IngestMemoryStore) enqueueWebhookIfWatchedLocked(chainNetworkID uint64, taskKey, source string, tr *model.DecodedTransfer, transferID int64) {
	if len(m.watched) == 0 || len(m.endpoints) == 0 {
		return
	}
	fromNorm := normalizeMemAddr(tr.FromAddress)
	toNorm := normalizeMemAddr(tr.ToAddress)
	matchedAddr := ""
	for _, w := range m.watched {
		if w.ChainNetworkID != chainNetworkID || !w.Enabled {
			continue
		}
		if fromNorm != "" && w.Address == fromNorm {
			matchedAddr = fromNorm
			break
		}
		if toNorm != "" && w.Address == toNorm {
			matchedAddr = toNorm
			break
		}
	}
	if matchedAddr == "" {
		return
	}
	amountStr := "0"
	if tr.Amount != nil {
		amountStr = tr.Amount.String()
	}
	eventID := fmt.Sprintf("%d:%s:%s:%d", chainNetworkID, tr.TxHash, tr.EventIndex, transferID)
	payloadBytes, err := json.Marshal(map[string]any{
		"eventType":      "transfer",
		"eventId":        eventID,
		"source":         source,
		"chainNetworkId": chainNetworkID,
		"taskKey":        taskKey,
		"blockHeight":    tr.BlockHeight,
		"txHash":         tr.TxHash,
		"eventIndex":     tr.EventIndex,
		"transferType":   string(tr.TransferType),
		"tokenAddress":   tr.TokenAddress,
		"fromAddress":    tr.FromAddress,
		"toAddress":      tr.ToAddress,
		"amount":         amountStr,
		"matchedAddress": matchedAddr,
		"decoderName":    tr.DecoderName,
		"decoderVersion": tr.DecoderVersion,
	})
	if err != nil {
		return
	}
	now := time.Now().UTC()
	for _, ep := range m.endpoints {
		if ep.ChainNetworkID != chainNetworkID || !ep.Enabled || !endpointSubscribesTransfer(ep.Events) {
			continue
		}
		dup := false
		for _, d := range m.deliveries {
			if d.EndpointID == ep.ID && d.EventID == eventID {
				dup = true
				break
			}
		}
		if dup {
			continue
		}
		m.deliveries = append(m.deliveries, model.WebhookDelivery{
			ID:             m.nextAdminID,
			EndpointID:     ep.ID,
			EndpointName:   ep.Name,
			EndpointURL:    ep.URL,
			ChainNetworkID: chainNetworkID,
			TaskKey:        taskKey,
			EventID:        eventID,
			Payload:        string(payloadBytes),
			Status:         "pending",
			CreatedAt:      now,
			UpdatedAt:      now,
		})
		m.nextAdminID++
	}
}

// endpointSubscribesTransfer 判断端点事件列表是否订阅了转账事件（空切片表示全部事件）。
// endpointSubscribesTransfer returns true if events is empty (all events) or contains "transfer".
func endpointSubscribesTransfer(events []string) bool {
	if len(events) == 0 {
		return true
	}
	for _, e := range events {
		if strings.EqualFold(strings.TrimSpace(e), "transfer") {
			return true
		}
	}
	return false
}

// RollbackNetworkFrom 删除指定链网络高度 >= fromHeight 的区块与转账记录，并回退游标递增 Reorg 计数。
// RollbackNetworkFrom deletes blocks and transfers >= fromHeight for chainNetworkID and rewinds cursors.
func (m *IngestMemoryStore) RollbackNetworkFrom(_ context.Context, chainNetworkID uint64, fromHeight uint64) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	for k := range m.blocks {
		if k.networkID == chainNetworkID && k.height >= fromHeight {
			delete(m.blocks, k)
		}
	}
	kept := m.transferRows[:0]
	orphaned := make(map[string]bool)
	for _, row := range m.transferRows {
		if row.Transfer.ChainNetworkID == chainNetworkID && row.Transfer.BlockHeight >= fromHeight {
			orphaned[fmt.Sprintf("%d:%s:%s:%d", chainNetworkID, row.Transfer.TxHash, row.Transfer.EventIndex, row.ID)] = true
			delete(m.transferTasks, row.ID)
			delete(m.transfers, ingestTransferKey{
				networkID:  chainNetworkID,
				taskKey:    row.TaskKey,
				txHash:     row.Transfer.TxHash,
				eventIndex: row.Transfer.EventIndex,
			})
			continue
		}
		kept = append(kept, row)
	}
	m.transferRows = kept
	for i := range m.deliveries {
		d := &m.deliveries[i]
		if !orphaned[d.EventID] || d.Status == "revoked" {
			continue
		}
		started := d.DispatchStarted || d.AttemptCount > 0 || d.Status == "delivered"
		d.Status, d.NextRetryAt, d.UpdatedAt = "revoked", nil, time.Now().UTC()
		if started {
			var payload map[string]json.RawMessage
			if err := json.Unmarshal([]byte(d.Payload), &payload); err != nil {
				return err
			}
			revertID := "revert:" + d.EventID
			payload["eventType"] = json.RawMessage(`"transfer.reverted"`)
			payload["revertsEventId"], _ = json.Marshal(d.EventID)
			payload["eventId"], _ = json.Marshal(revertID)
			body, err := json.Marshal(payload)
			if err != nil {
				return err
			}
			m.deliveries = append(m.deliveries, model.WebhookDelivery{ID: m.nextAdminID,
				EndpointID: d.EndpointID, EndpointName: d.EndpointName, EndpointURL: d.EndpointURL,
				ChainNetworkID: chainNetworkID, TaskKey: d.TaskKey, EventID: revertID,
				Payload: string(body), Status: "pending", CreatedAt: d.UpdatedAt, UpdatedAt: d.UpdatedAt})
			m.nextAdminID++
		}
	}

	// 仅回退位于回滚区间内的任务游标；落后的任务不能被推进到分叉点。
	// Rewind only cursors inside the rolled-back range; never advance a lagging task to the fork point.
	prefix := fmt.Sprintf("%d:", chainNetworkID)
	prev, hasPrev := m.blocks[ingestBlockKey{networkID: chainNetworkID, height: fromHeight - 1}]
	for key, tc := range m.taskCursors {
		if !strings.HasPrefix(key, prefix) || tc.height < fromHeight {
			continue
		}
		if fromHeight == 0 || !hasPrev {
			delete(m.taskCursors, key)
		} else {
			tc.height, tc.hash = prev.Height, prev.Hash
			tc.reorgEvents++
			m.taskCursors[key] = tc
		}
	}
	cur := m.netCursors[chainNetworkID]
	cur.reorgEvents++
	if fromHeight == 0 {
		delete(m.netCursors, chainNetworkID)
		return nil
	}
	if hasPrev {
		cur.height = prev.Height
		cur.hash = prev.Hash
		m.netCursors[chainNetworkID] = cur
	} else {
		delete(m.netCursors, chainNetworkID)
	}
	return nil
}

// ListDecodedTransfers 按 (block_number DESC, id DESC) 执行 Keyset 游标分页查询。
// ListDecodedTransfers executes keyset-paginated queries ordered by (block_number DESC, id DESC).
func (m *IngestMemoryStore) ListDecodedTransfers(_ context.Context, filter model.DecodedTransferFilter) ([]model.StoredTransfer, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	limit := filter.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}

	var matched []model.StoredTransfer
	for _, row := range m.transferRows {
		tr := row.Transfer
		if filter.ChainNetworkID != 0 && tr.ChainNetworkID != filter.ChainNetworkID {
			continue
		}
		if _, ok := m.transferTasks[row.ID][filter.TaskKey]; filter.TaskKey != "" && !ok {
			continue
		}
		if filter.TokenAddress != "" && tr.TokenAddress != filter.TokenAddress {
			continue
		}
		if filter.Address != "" && tr.FromAddress != filter.Address && tr.ToAddress != filter.Address {
			continue
		}
		if filter.HasCursor {
			if tr.BlockHeight > filter.CursorBlock || (tr.BlockHeight == filter.CursorBlock && row.ID >= filter.CursorID) {
				continue
			}
		}
		if tk, ok := m.tokens[tokenMapKey(tr.ChainNetworkID, tr.TokenAddress)]; ok {
			row.Transfer.TokenSymbol = tk.Symbol
			row.Transfer.TokenDecimals = tk.Decimals
		}
		matched = append(matched, row)
	}

	sort.Slice(matched, func(i, j int) bool {
		if matched[i].Transfer.BlockHeight != matched[j].Transfer.BlockHeight {
			return matched[i].Transfer.BlockHeight > matched[j].Transfer.BlockHeight
		}
		return matched[i].ID > matched[j].ID
	})
	if len(matched) > limit {
		matched = matched[:limit]
	}
	for i := range matched {
		for task := range m.transferTasks[matched[i].ID] {
			matched[i].TaskKeys = append(matched[i].TaskKeys, task)
		}
		sort.Strings(matched[i].TaskKeys)
	}
	return matched, nil
}

// ListTaskOverviews 返回指定链网络下所有任务声明及其最新游标进度与 Reorg 计数。
// ListTaskOverviews returns all task declarations joined with cursor progress and reorg counts in memory.
func (m *IngestMemoryStore) ListTaskOverviews(_ context.Context, chainNetworkID uint64) ([]model.TaskOverview, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	prefix := fmt.Sprintf("%d:", chainNetworkID)
	var out []model.TaskOverview
	for key, spec := range m.tasks {
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		tc := m.taskCursors[key]
		out = append(out, model.TaskOverview{
			TaskKey:           spec.TaskKey,
			DecoderName:       spec.DecoderName,
			DecoderVersion:    spec.DecoderVersion,
			ScopeName:         spec.ScopeName,
			Enabled:           spec.Enabled,
			LastScannedHeight: tc.height,
			LastBlockHash:     tc.hash,
			ReorgEvents:       tc.reorgEvents,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].TaskKey < out[j].TaskKey
	})
	return out, nil
}

// ListNetworks 返回内存中已注册的全部链网络（按 ID 升序）。
// ListNetworks returns all registered in-memory chain networks ordered by ID.
func (m *IngestMemoryStore) ListNetworks(_ context.Context) ([]model.ChainNetworkInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := make([]model.ChainNetworkInfo, 0, len(m.networks))
	for _, meta := range m.networks {
		out = append(out, model.ChainNetworkInfo{
			ID:            meta.id,
			ChainType:     meta.identity.ChainType,
			Network:       meta.identity.Network,
			NativeChainID: meta.identity.NativeChainID,
			GenesisHash:   meta.identity.GenesisHash,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// UpdateTokenMeta 幂等更新内存代币元信息（与 IngestPostgresStore.UpdateTokenMeta 语义对齐）。
// UpdateTokenMeta idempotently updates in-memory token metadata, matching PostgreSQL semantics.
func (m *IngestMemoryStore) UpdateTokenMeta(_ context.Context, chainNetworkID uint64, meta model.TokenMeta) error {
	addr := strings.TrimSpace(meta.ContractAddress)
	if addr == "" {
		return fmt.Errorf("empty token contract address")
	}
	if meta.TokenType == "" {
		meta.TokenType = "ERC20"
	}
	meta.ContractAddress = addr
	m.mu.Lock()
	m.tokens[tokenMapKey(chainNetworkID, addr)] = meta
	m.mu.Unlock()
	return nil
}

// ListPendingTokens 返回尚未补全 symbol 与 decimals 的 ERC-20 代币合约地址列表。
// ListPendingTokens returns ERC-20 token addresses missing both symbol and decimals in memory.
func (m *IngestMemoryStore) ListPendingTokens(_ context.Context, chainNetworkID uint64, limit int) ([]string, error) {
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	prefix := fmt.Sprintf("%d:", chainNetworkID)
	m.mu.RLock()
	defer m.mu.RUnlock()

	var out []string
	for k, tk := range m.tokens {
		if !strings.HasPrefix(k, prefix) {
			continue
		}
		if (tk.TokenType == "ERC20" || tk.TokenType == "TRC20") && tk.Symbol == "" && tk.Decimals == 0 {
			out = append(out, tk.ContractAddress)
		}
	}
	sort.Strings(out)
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// tokenMapKey 构造内存代币元信息映射键。
// tokenMapKey builds the composite map key for in-memory token metadata.
func tokenMapKey(chainNetworkID uint64, addr string) string {
	return fmt.Sprintf("%d:%s", chainNetworkID, strings.TrimSpace(addr))
}

// chainTypeByIDLocked 在持有锁时按 chainNetworkID 查找链家族类型。
// chainTypeByIDLocked resolves the ChainType for chainNetworkID while holding m.mu.
func (m *IngestMemoryStore) chainTypeByIDLocked(chainNetworkID uint64) model.ChainType {
	for _, meta := range m.networks {
		if meta.id == chainNetworkID {
			return meta.identity.ChainType
		}
	}
	return model.ChainTypeEVM
}

// memoryTokenType 按链家族与统一转账类型映射为与 chain_token.token_type 一致的标签（区分 ERC20 / TRC20 / SPL）。
// memoryTokenType maps (chainType, TransferType) to chain_token.token_type strings.
func memoryTokenType(chainType model.ChainType, t model.TransferType) string {
	switch t {
	case model.TransferTypeNative:
		return "NATIVE"
	case model.TransferTypeNFT:
		if chainType == model.ChainTypeTRON {
			return "TRC721"
		}
		return "ERC721"
	default:
		switch chainType {
		case model.ChainTypeTRON:
			return "TRC20"
		case model.ChainTypeSolana:
			return "SPL"
		default:
			return "ERC20"
		}
	}
}

// duplicateTransferIDLocked 返回规范流水 ID，仅为非 EVM 链保留历史五元组兼容。
// duplicateTransferIDLocked returns the canonical row ID, retaining tuple fallback only outside EVM.
func (m *IngestMemoryStore) duplicateTransferIDLocked(chainNetworkID uint64, chainType model.ChainType, tr *model.DecodedTransfer) int64 {
	isAlc := strings.HasPrefix(tr.EventIndex, "alc:")
	var fallback int64
	for _, row := range m.transferRows {
		if row.Transfer.ChainNetworkID != chainNetworkID || row.Transfer.TxHash != tr.TxHash {
			continue
		}
		if row.Transfer.EventIndex == tr.EventIndex {
			return row.ID
		}
		// 若任一侧为 alc: 格式，则按五元组 (token, from, to, amount, type) 双向兜底去重。
		// When either side uses an alc: locator, fall back to bidirectional 5-tuple matching.
		if chainType == model.ChainTypeEVM || (!isAlc && !strings.HasPrefix(row.Transfer.EventIndex, "alc:")) {
			continue
		}
		amtMatch := (row.Transfer.Amount == nil && tr.Amount == nil) ||
			(row.Transfer.Amount != nil && tr.Amount != nil && row.Transfer.Amount.Cmp(tr.Amount) == 0)
		if row.Transfer.TokenAddress == tr.TokenAddress &&
			row.Transfer.FromAddress == tr.FromAddress &&
			row.Transfer.ToAddress == tr.ToAddress &&
			row.Transfer.TransferType == tr.TransferType &&
			amtMatch && fallback == 0 {
			fallback = row.ID
		}
	}
	return fallback
}

// Close 为空操作。
// Close is a no-op.
func (m *IngestMemoryStore) Close() error { return nil }
