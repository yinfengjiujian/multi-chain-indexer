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

// 编译期断言，确保 IngestPostgresStore 实现 ports.AdminStore 接口。
// Compile-time check ensuring IngestPostgresStore satisfies ports.AdminStore.
var _ ports.AdminStore = (*IngestPostgresStore)(nil)

// ListWatchedAddresses 查询指定链网络下的全部监听地址配置（按 id 升序）。
// ListWatchedAddresses returns all watched address rows for the given network ordered by id.
func (p *IngestPostgresStore) ListWatchedAddresses(ctx context.Context, chainNetworkID uint64) ([]model.WatchedAddress, error) {
	rows, err := p.pool.Query(ctx,
		`SELECT id, chain_network_id, address, label, is_enabled, created_at, updated_at
		 FROM watched_address
		 WHERE chain_network_id = $1
		 ORDER BY id DESC`,
		int64(chainNetworkID),
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []model.WatchedAddress
	for rows.Next() {
		var item model.WatchedAddress
		var netID int64
		if err := rows.Scan(&item.ID, &netID, &item.Address, &item.Label, &item.Enabled, &item.CreatedAt, &item.UpdatedAt); err != nil {
			return nil, err
		}
		item.ChainNetworkID = uint64(netID)
		out = append(out, item)
	}
	return out, rows.Err()
}

// CreateWatchedAddress 幂等新增或更新监听地址（EVM 0x 地址小写归一化，Base58 保留大小写）。
// CreateWatchedAddress upserts a watched address row (lowercasing 0x EVM addresses while preserving Base58).
func (p *IngestPostgresStore) CreateWatchedAddress(ctx context.Context, chainNetworkID uint64, address, label string, enabled bool) (model.WatchedAddress, error) {
	addr := normalizeAdminAddr(address)
	if addr == "" {
		return model.WatchedAddress{}, fmt.Errorf("address must not be empty")
	}
	var item model.WatchedAddress
	var netID int64
	err := p.pool.QueryRow(ctx,
		`INSERT INTO watched_address (chain_network_id, address, label, is_enabled, updated_at)
		 VALUES ($1, $2, $3, $4, NOW())
		 ON CONFLICT (chain_network_id, address) DO UPDATE
		 SET label = EXCLUDED.label,
		     is_enabled = EXCLUDED.is_enabled,
		     updated_at = NOW()
		 RETURNING id, chain_network_id, address, label, is_enabled, created_at, updated_at`,
		int64(chainNetworkID), addr, strings.TrimSpace(label), enabled,
	).Scan(&item.ID, &netID, &item.Address, &item.Label, &item.Enabled, &item.CreatedAt, &item.UpdatedAt)
	if err != nil {
		return model.WatchedAddress{}, err
	}
	item.ChainNetworkID = uint64(netID)
	return item, nil
}

// UpdateWatchedAddress 按 ID 更新监听地址的备注标签或启用状态。
// UpdateWatchedAddress updates label and/or enabled flag for a watched address owned by the network.
func (p *IngestPostgresStore) UpdateWatchedAddress(ctx context.Context, chainNetworkID uint64, id int64, label *string, enabled *bool) (model.WatchedAddress, error) {
	var item model.WatchedAddress
	var netID int64
	err := p.pool.QueryRow(ctx,
		`UPDATE watched_address
		 SET label = COALESCE($3, label),
		     is_enabled = COALESCE($4, is_enabled),
		     updated_at = NOW()
		 WHERE chain_network_id = $1 AND id = $2
		 RETURNING id, chain_network_id, address, label, is_enabled, created_at, updated_at`,
		int64(chainNetworkID), id, label, enabled,
	).Scan(&item.ID, &netID, &item.Address, &item.Label, &item.Enabled, &item.CreatedAt, &item.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return model.WatchedAddress{}, coreerrors.ErrNotFound
	}
	if err != nil {
		return model.WatchedAddress{}, err
	}
	item.ChainNetworkID = uint64(netID)
	return item, nil
}

// DeleteWatchedAddress 删除指定链网络下的监听地址记录。
// DeleteWatchedAddress removes a watched address row belonging to the given network.
func (p *IngestPostgresStore) DeleteWatchedAddress(ctx context.Context, chainNetworkID uint64, id int64) error {
	tag, err := p.pool.Exec(ctx,
		`DELETE FROM watched_address WHERE chain_network_id = $1 AND id = $2`,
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

// ListWebhookEndpoints 查询指定链网络下的全部 Webhook 回调端点。
// ListWebhookEndpoints lists all configured webhook endpoints for the given network.
func (p *IngestPostgresStore) ListWebhookEndpoints(ctx context.Context, chainNetworkID uint64) ([]model.WebhookEndpoint, error) {
	rows, err := p.pool.Query(ctx,
		`SELECT id, chain_network_id, name, url, secret_env_key, events, is_enabled, created_at, updated_at
		 FROM webhook_endpoint
		 WHERE chain_network_id = $1
		 ORDER BY id DESC`,
		int64(chainNetworkID),
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []model.WebhookEndpoint
	for rows.Next() {
		var ep model.WebhookEndpoint
		var netID int64
		if err := rows.Scan(&ep.ID, &netID, &ep.Name, &ep.URL, &ep.SecretEnvKey, &ep.Events, &ep.Enabled, &ep.CreatedAt, &ep.UpdatedAt); err != nil {
			return nil, err
		}
		ep.ChainNetworkID = uint64(netID)
		if ep.Events == nil {
			ep.Events = []string{}
		}
		out = append(out, ep)
	}
	return out, rows.Err()
}

// CreateWebhookEndpoint 幂等创建或更新 Webhook 端点（仅存密钥环境变量引用名）。
// CreateWebhookEndpoint upserts a webhook endpoint storing only the secret env-var name.
func (p *IngestPostgresStore) CreateWebhookEndpoint(ctx context.Context, ep model.WebhookEndpoint) (model.WebhookEndpoint, error) {
	events := ep.Events
	if events == nil {
		events = []string{}
	}
	var out model.WebhookEndpoint
	var netID int64
	err := p.pool.QueryRow(ctx,
		`INSERT INTO webhook_endpoint (chain_network_id, name, url, secret_env_key, events, is_enabled, updated_at)
		 VALUES ($1, $2, $3, $4, $5, $6, NOW())
		 ON CONFLICT (chain_network_id, name) DO UPDATE
		 SET url = EXCLUDED.url,
		     secret_env_key = EXCLUDED.secret_env_key,
		     events = EXCLUDED.events,
		     is_enabled = EXCLUDED.is_enabled,
		     updated_at = NOW()
		 RETURNING id, chain_network_id, name, url, secret_env_key, events, is_enabled, created_at, updated_at`,
		int64(ep.ChainNetworkID), strings.TrimSpace(ep.Name), strings.TrimSpace(ep.URL),
		strings.TrimSpace(ep.SecretEnvKey), events, ep.Enabled,
	).Scan(&out.ID, &netID, &out.Name, &out.URL, &out.SecretEnvKey, &out.Events, &out.Enabled, &out.CreatedAt, &out.UpdatedAt)
	if err != nil {
		return model.WebhookEndpoint{}, err
	}
	out.ChainNetworkID = uint64(netID)
	if out.Events == nil {
		out.Events = []string{}
	}
	return out, nil
}

// UpdateWebhookEndpoint 更新指定 Webhook 端点的 URL、密钥环境变量名、订阅事件或启用状态。
// UpdateWebhookEndpoint updates mutable fields on a webhook endpoint owned by the network.
func (p *IngestPostgresStore) UpdateWebhookEndpoint(
	ctx context.Context,
	chainNetworkID uint64,
	id int64,
	url *string,
	secretEnvKey *string,
	events *[]string,
	enabled *bool,
) (model.WebhookEndpoint, error) {
	var eventsArg []string
	var hasEvents bool
	if events != nil {
		hasEvents = true
		eventsArg = *events
		if eventsArg == nil {
			eventsArg = []string{}
		}
	}
	var out model.WebhookEndpoint
	var netID int64
	err := p.pool.QueryRow(ctx,
		`UPDATE webhook_endpoint
		 SET url = COALESCE($3, url),
		     secret_env_key = COALESCE($4, secret_env_key),
		     events = CASE WHEN $5 THEN $6::text[] ELSE events END,
		     is_enabled = COALESCE($7, is_enabled),
		     updated_at = NOW()
		 WHERE chain_network_id = $1 AND id = $2
		 RETURNING id, chain_network_id, name, url, secret_env_key, events, is_enabled, created_at, updated_at`,
		int64(chainNetworkID), id, url, secretEnvKey, hasEvents, eventsArg, enabled,
	).Scan(&out.ID, &netID, &out.Name, &out.URL, &out.SecretEnvKey, &out.Events, &out.Enabled, &out.CreatedAt, &out.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return model.WebhookEndpoint{}, coreerrors.ErrNotFound
	}
	if err != nil {
		return model.WebhookEndpoint{}, err
	}
	out.ChainNetworkID = uint64(netID)
	if out.Events == nil {
		out.Events = []string{}
	}
	return out, nil
}

// DeleteWebhookEndpoint 删除指定 Webhook 端点（关联投递记录随外键级联删除）。
// DeleteWebhookEndpoint deletes a webhook endpoint (cascading delivery rows via foreign key).
func (p *IngestPostgresStore) DeleteWebhookEndpoint(ctx context.Context, chainNetworkID uint64, id int64) error {
	tag, err := p.pool.Exec(ctx,
		`DELETE FROM webhook_endpoint WHERE chain_network_id = $1 AND id = $2`,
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

// ListWebhookDeliveries 联表查询 Webhook 投递审计记录，支持按状态筛选。
// ListWebhookDeliveries lists recent webhook delivery audit rows with optional status filtering.
func (p *IngestPostgresStore) ListWebhookDeliveries(ctx context.Context, chainNetworkID uint64, status string, limit int) ([]model.WebhookDelivery, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	conds := []string{"d.chain_network_id = $1"}
	args := []any{int64(chainNetworkID)}
	if s := strings.TrimSpace(status); s != "" {
		args = append(args, s)
		conds = append(conds, fmt.Sprintf("d.status = $%d", len(args)))
	}
	args = append(args, limit)
	query := fmt.Sprintf(
		`SELECT d.id, d.endpoint_id, e.name, e.url, d.chain_network_id, d.task_key, d.event_id,
		        d.payload::text, d.status, d.attempt_count, d.last_http_status, d.last_error,
		        d.next_retry_at, d.created_at, d.updated_at
		 FROM webhook_delivery d
		 JOIN webhook_endpoint e ON e.id = d.endpoint_id
		 WHERE %s
		 ORDER BY d.id DESC
		 LIMIT $%d`,
		strings.Join(conds, " AND "), len(args),
	)
	rows, err := p.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []model.WebhookDelivery
	for rows.Next() {
		var d model.WebhookDelivery
		var netID int64
		if err := rows.Scan(
			&d.ID, &d.EndpointID, &d.EndpointName, &d.EndpointURL, &netID, &d.TaskKey, &d.EventID,
			&d.Payload, &d.Status, &d.AttemptCount, &d.LastHTTPStatus, &d.LastError,
			&d.NextRetryAt, &d.CreatedAt, &d.UpdatedAt,
		); err != nil {
			return nil, err
		}
		d.ChainNetworkID = uint64(netID)
		out = append(out, d)
	}
	return out, rows.Err()
}

// RetryWebhookDelivery 将失败或重试中的投递记录重置为 pending，供 webhook.Worker 立即重新拉取。
// RetryWebhookDelivery resets a delivery row back to pending so webhook.Worker picks it up immediately.
func (p *IngestPostgresStore) RetryWebhookDelivery(ctx context.Context, chainNetworkID uint64, id int64) error {
	tag, err := p.pool.Exec(ctx,
		`UPDATE webhook_delivery
		 SET status = 'pending',
		     attempt_count = 0,
		     last_error = '',
		     next_retry_at = NULL,
		     updated_at = NOW()
		 WHERE chain_network_id = $1 AND id = $2 AND status <> 'revoked'`,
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

// ListFailedEvents 查询 failed_events 死信队列记录，支持按状态筛选。
// ListFailedEvents lists dead-letter queue rows with optional status filtering.
func (p *IngestPostgresStore) ListFailedEvents(ctx context.Context, chainNetworkID uint64, status string, limit int) ([]model.FailedEvent, error) {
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
		`SELECT id, chain_network_id, task_key, block_number, tx_hash, event_index,
		        decoder_name, decoder_version, error_message, raw_payload::text,
		        status, retry_count, created_at, updated_at
		 FROM failed_events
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

	var out []model.FailedEvent
	for rows.Next() {
		var item model.FailedEvent
		var netID, blockNum int64
		if err := rows.Scan(
			&item.ID, &netID, &item.TaskKey, &blockNum, &item.TxHash, &item.EventIndex,
			&item.DecoderName, &item.DecoderVersion, &item.ErrorMessage, &item.RawPayload,
			&item.Status, &item.RetryCount, &item.CreatedAt, &item.UpdatedAt,
		); err != nil {
			return nil, err
		}
		item.ChainNetworkID = uint64(netID)
		item.BlockNumber = uint64(blockNum)
		out = append(out, item)
	}
	return out, rows.Err()
}

// EnqueueFailedEvent 幂等将解码失败的毒丸事件写入 failed_events 死信队列。
// EnqueueFailedEvent idempotently persists a poison-pill decoding failure into failed_events.
func (p *IngestPostgresStore) EnqueueFailedEvent(ctx context.Context, ev model.FailedEvent) error {
	raw := strings.TrimSpace(ev.RawPayload)
	if raw == "" {
		raw = "{}"
	}
	_, err := p.pool.Exec(ctx,
		`INSERT INTO failed_events
		 (chain_network_id, task_key, block_number, tx_hash, event_index, decoder_name, decoder_version, error_message, raw_payload, status, updated_at)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9::jsonb,'open',NOW())
		 ON CONFLICT (chain_network_id, task_key, tx_hash, event_index) DO UPDATE
		 SET error_message = EXCLUDED.error_message,
		     retry_count = failed_events.retry_count + 1,
		     updated_at = NOW()`,
		int64(ev.ChainNetworkID), ev.TaskKey, int64(ev.BlockNumber),
		ev.TxHash, ev.EventIndex, ev.DecoderName, ev.DecoderVersion,
		ev.ErrorMessage, raw,
	)
	return err
}

// UpdateFailedEventStatus 更新死信记录的处理状态（open / replayed / ignored）。
// UpdateFailedEventStatus updates the status of a failed_events DLQ entry.
func (p *IngestPostgresStore) UpdateFailedEventStatus(ctx context.Context, chainNetworkID uint64, id int64, status string) error {
	tag, err := p.pool.Exec(ctx,
		`UPDATE failed_events
		 SET status = $3,
		     updated_at = NOW()
		 WHERE chain_network_id = $1 AND id = $2`,
		int64(chainNetworkID), id, status,
	)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return coreerrors.ErrNotFound
	}
	return nil
}

// normalizeAdminAddr 对 0x 前缀 EVM 地址转小写，保留 TRON/Solana Base58 大小写敏感性。
// normalizeAdminAddr lowercases 0x-prefixed EVM addresses while preserving Base58 case sensitivity.
func normalizeAdminAddr(raw string) string {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, "0x") || strings.HasPrefix(s, "0X") {
		return strings.ToLower(s)
	}
	return s
}
