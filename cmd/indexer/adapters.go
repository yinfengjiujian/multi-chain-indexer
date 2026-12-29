package main

import (
	"context"
	"hash/fnv"

	"github.com/yinfengjiujian/multi-chain-indexer/internal/chains/evm/tokenmeta"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/config"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/ports"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/engine/runner"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/engine/scope"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/storage/postgres"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/webhook"
)

// networkStore 组合启动期网络注册、任务落表与读写所需能力，统一兼容 PG 与内存实现。
// networkStore groups network registration, task syncing, and ingest operations across PG and memory stores.
type networkStore interface {
	ports.IngestStore
	ports.QueryStore
	ports.BackfillStore
	ports.GapStore
	runner.FailedEventStore
	tokenmeta.TokenMetaStore
	EnsureNetwork(ctx context.Context, ident model.NetworkIdentity) (uint64, error)
	SyncTasks(ctx context.Context, chainNetworkID uint64, tasks []model.TaskSpec) error
	Close() error
}

// pgAddressLoader 将 PostgreSQL watched_address 读取适配为 scope.AddressLoader 接口。
// pgAddressLoader adapts PostgreSQL watched_address reads to scope.AddressLoader without coupling layers.
type pgAddressLoader struct {
	// PostgreSQL 存储实例。
	// PostgreSQL store handle.
	store *postgres.IngestPostgresStore
	// 当前热加载器绑定的链网络 ID。
	// Chain network ID scoped for watched address queries.
	chainNetworkID uint64
}

// LoadAddressUpdatesSince 读取指定网络 id > afterID 的监听地址变更记录。
// LoadAddressUpdatesSince fetches watched address updates past afterID for the bound network.
func (l pgAddressLoader) LoadAddressUpdatesSince(ctx context.Context, afterID uint64, limit int) ([]scope.AddressUpdate, error) {
	rows, err := l.store.ListWatchedAddressUpdatesSince(ctx, l.chainNetworkID, afterID, limit)
	if err != nil {
		return nil, err
	}
	out := make([]scope.AddressUpdate, 0, len(rows))
	for _, r := range rows {
		out = append(out, scope.AddressUpdate{ID: r.ID, Address: r.Address, Enabled: r.Enabled})
	}
	return out, nil
}

// pgDeliveryStore 将 PostgreSQL webhook_delivery 队列表操作适配为 webhook.DeliveryStore。
// pgDeliveryStore adapts PostgreSQL webhook_delivery persistence to webhook.DeliveryStore.
type pgDeliveryStore struct {
	// PostgreSQL 存储实例。
	// PostgreSQL store handle.
	store *postgres.IngestPostgresStore
}

// ListDueDeliveries 读取到期 Webhook 任务并转换为 webhook.DueDelivery。
// ListDueDeliveries loads due webhook rows and converts them into webhook.DueDelivery values.
func (s pgDeliveryStore) ListDueDeliveries(ctx context.Context, chainNetworkID uint64, limit int) ([]webhook.DueDelivery, error) {
	rows, err := s.store.ListDueWebhookDeliveries(ctx, chainNetworkID, limit)
	if err != nil {
		return nil, err
	}
	out := make([]webhook.DueDelivery, 0, len(rows))
	for _, r := range rows {
		out = append(out, webhook.DueDelivery{
			ID:           r.ID,
			EndpointURL:  r.EndpointURL,
			SecretEnvKey: r.SecretEnvKey,
			EventID:      r.EventID,
			Payload:      r.Payload,
			AttemptCount: r.AttemptCount,
		})
	}
	return out, nil
}

// BeginWebhookDispatch 在发出请求前确认记录未作废。
// BeginWebhookDispatch checks that rollback has not revoked the delivery before dispatch.
func (s pgDeliveryStore) BeginWebhookDispatch(ctx context.Context, id int64) (bool, error) {
	return s.store.BeginWebhookDispatch(ctx, id)
}

// MarkDeliveryResult 将投递结果持久化回 webhook_delivery 表。
// MarkDeliveryResult persists a webhook delivery attempt outcome back to PostgreSQL.
func (s pgDeliveryStore) MarkDeliveryResult(ctx context.Context, id int64, outcome webhook.DeliveryOutcome) error {
	return s.store.UpdateWebhookDeliveryResult(
		ctx, id, outcome.Status, outcome.AttemptCount, outcome.HTTPStatus, outcome.LastError, outcome.NextRetryAt,
	)
}

// toTaskSpecs 将配置层的 TaskConfig 切片转换为核心层 model.TaskSpec 供存储层落表。
// toTaskSpecs converts config.TaskConfig entries into model.TaskSpec records for storage syncing.
func toTaskSpecs(tasks []config.TaskConfig) []model.TaskSpec {
	out := make([]model.TaskSpec, 0, len(tasks))
	for _, t := range tasks {
		out = append(out, model.TaskSpec{
			TaskKey:        t.TaskKey,
			DecoderName:    t.Decoder,
			DecoderVersion: t.DecoderVersion,
			ScopeName:      t.Scope,
			ScopeParams:    t.ScopeParams,
			StartHeight:    t.StartBlock,
			Enabled:        t.Enabled,
		})
	}
	return out
}

// networkLockKey 将网络标识稳定映射为 PostgreSQL Advisory Lock 所需的非负 int64 键值。
// networkLockKey hashes a network key into a deterministic non-negative int64 advisory lock key.
func networkLockKey(network string) int64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte("mci:" + network))
	return int64(h.Sum64() & 0x7fffffffffffffff)
}

// backfillLockKey 生成与主扫描锁互斥分离的历史回填专用 Advisory Lock 键值，防止 api 与 indexer 双进程抢同一个回填任务。
// backfillLockKey hashes a network key into a dedicated advisory lock key so api and indexer processes never double-claim backfill jobs.
func backfillLockKey(network string) int64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte("mci:backfill:" + network))
	return int64(h.Sum64() & 0x7fffffffffffffff)
}
