package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// WatchedAddressRow 表示从 watched_address 表按 ID 游标读出的单条变更记录。
// WatchedAddressRow represents a single incremental row read from watched_address.
type WatchedAddressRow struct {
	ID      uint64
	Address string
	Enabled bool
}

// ListWatchedAddressUpdatesSince 按主键 ID 游标增量查询监听地址变更（含禁用记录用于内存移除）。
// ListWatchedAddressUpdatesSince reads watched_address rows with id > afterID for incremental hot reload.
func (p *IngestPostgresStore) ListWatchedAddressUpdatesSince(ctx context.Context, chainNetworkID uint64, afterID uint64, limit int) ([]WatchedAddressRow, error) {
	if limit <= 0 || limit > 1000 {
		limit = 500
	}
	rows, err := p.pool.Query(ctx,
		`SELECT id, address, is_enabled
		 FROM watched_address
		 WHERE chain_network_id = $1 AND id > $2
		 ORDER BY id ASC
		 LIMIT $3`,
		int64(chainNetworkID), int64(afterID), limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []WatchedAddressRow
	for rows.Next() {
		var id int64
		var r WatchedAddressRow
		if err := rows.Scan(&id, &r.Address, &r.Enabled); err != nil {
			return nil, err
		}
		r.ID = uint64(id)
		out = append(out, r)
	}
	return out, rows.Err()
}

// WebhookDeliveryRow 表示联表查询得到的到期 Webhook 投递任务。
// WebhookDeliveryRow represents a due webhook delivery joined with its endpoint metadata.
type WebhookDeliveryRow struct {
	ID           int64
	EndpointURL  string
	SecretEnvKey string
	EventID      string
	Payload      []byte
	AttemptCount int
}

// ListDueWebhookDeliveries 查询指定链网络下待投递或退避到期的 Webhook 任务（仅取启用端点）。
// ListDueWebhookDeliveries loads pending or due-for-retry webhook deliveries for enabled endpoints.
func (p *IngestPostgresStore) ListDueWebhookDeliveries(ctx context.Context, chainNetworkID uint64, limit int) ([]WebhookDeliveryRow, error) {
	if limit <= 0 || limit > 200 {
		limit = 20
	}
	rows, err := p.pool.Query(ctx,
		`SELECT d.id, e.url, e.secret_env_key, d.event_id, d.payload::text, d.attempt_count
		 FROM webhook_delivery d
		 JOIN webhook_endpoint e ON e.id = d.endpoint_id
		 WHERE d.chain_network_id = $1
		   AND e.is_enabled = TRUE
		   AND d.status IN ('pending', 'retrying')
		   AND (d.next_retry_at IS NULL OR d.next_retry_at <= NOW())
		 ORDER BY d.id ASC
		 LIMIT $2`,
		int64(chainNetworkID), limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []WebhookDeliveryRow
	for rows.Next() {
		var r WebhookDeliveryRow
		var payloadText string
		if err := rows.Scan(&r.ID, &r.EndpointURL, &r.SecretEnvKey, &r.EventID, &payloadText, &r.AttemptCount); err != nil {
			return nil, err
		}
		r.Payload = []byte(payloadText)
		out = append(out, r)
	}
	return out, rows.Err()
}

// BeginWebhookDispatch 在发送前持久化可能已发送标记，回滚已作废时拒绝发送。
// BeginWebhookDispatch durably marks possible delivery before HTTP and rejects revoked work.
func (p *IngestPostgresStore) BeginWebhookDispatch(ctx context.Context, id int64) (bool, error) {
	tag, err := p.pool.Exec(ctx, `UPDATE webhook_delivery SET dispatch_started = TRUE
		WHERE id = $1 AND status IN ('pending', 'retrying')`, id)
	return tag.RowsAffected() != 0, err
}

// UpdateWebhookDeliveryResult 写回 Webhook 投递结果，但不复活已作废的记录。
// UpdateWebhookDeliveryResult persists delivery status, attempt count, HTTP status, error, and next_retry_at.
func (p *IngestPostgresStore) UpdateWebhookDeliveryResult(
	ctx context.Context,
	id int64,
	status string,
	attemptCount int,
	httpStatus int,
	lastErr string,
	nextRetryAt *time.Time,
) error {
	_, err := p.pool.Exec(ctx,
		`UPDATE webhook_delivery
		 SET status = $2,
		     attempt_count = $3,
		     last_http_status = $4,
		     last_error = $5,
		     next_retry_at = $6,
		     updated_at = NOW()
		 WHERE id = $1 AND status <> 'revoked'`,
		id, status, attemptCount, httpStatus, lastErr, nextRetryAt,
	)
	return err
}

// FailedEventRecord 描述写入 failed_events 死信队列的单条异常事件记录。
// FailedEventRecord describes a poison-pill decoding failure stored in failed_events.
type FailedEventRecord struct {
	ChainNetworkID uint64
	TaskKey        string
	BlockNumber    uint64
	TxHash         string
	EventIndex     string
	DecoderName    string
	DecoderVersion string
	ErrorMessage   string
	RawPayload     any
}

// RecordFailedEvent 幂等写入或累加 failed_events 死信队列记录，供人工排查或重放。
// RecordFailedEvent idempotently inserts or updates a failed_events DLQ entry for inspection or replay.
func (p *IngestPostgresStore) RecordFailedEvent(ctx context.Context, rec FailedEventRecord) error {
	rawBytes := []byte("{}")
	if rec.RawPayload != nil {
		b, err := json.Marshal(rec.RawPayload)
		if err != nil {
			return fmt.Errorf("marshal failed event payload: %w", err)
		}
		rawBytes = b
	}
	_, err := p.pool.Exec(ctx,
		`INSERT INTO failed_events
		 (chain_network_id, task_key, block_number, tx_hash, event_index, decoder_name, decoder_version, error_message, raw_payload, status, updated_at)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9::jsonb,'open',NOW())
		 ON CONFLICT (chain_network_id, task_key, tx_hash, event_index) DO UPDATE
		 SET error_message = EXCLUDED.error_message,
		     retry_count = failed_events.retry_count + 1,
		     updated_at = NOW()`,
		int64(rec.ChainNetworkID), rec.TaskKey, int64(rec.BlockNumber),
		rec.TxHash, rec.EventIndex, rec.DecoderName, rec.DecoderVersion,
		rec.ErrorMessage, string(rawBytes),
	)
	return err
}
