ALTER TABLE webhook_delivery ADD COLUMN IF NOT EXISTS transfer_id BIGINT;
ALTER TABLE webhook_delivery ADD COLUMN IF NOT EXISTS dispatch_started BOOLEAN NOT NULL DEFAULT FALSE;

-- 旧队列没有发送前标记；升级时保守地将已有通知视为可能已发。
-- Legacy deliveries lacked a pre-send marker; conservatively treat them as possibly sent.
UPDATE webhook_delivery d
SET transfer_id = t.id, dispatch_started = TRUE
FROM chain_transfer t
WHERE d.transfer_id IS NULL AND d.chain_network_id = t.chain_network_id
  AND d.payload->>'eventType' = 'transfer'
  AND d.event_id = concat(t.chain_network_id, ':', t.tx_hash, ':', t.event_index);

CREATE INDEX IF NOT EXISTS idx_webhook_delivery_transfer ON webhook_delivery (transfer_id)
    WHERE transfer_id IS NOT NULL;

-- 转账删除时原子作废通知，并向可能收到原通知的同一端点投递撤销；保留审计行。
-- Void originals on transfer deletion, compensate possibly notified endpoints, and retain the audit trail.
CREATE OR REPLACE FUNCTION revoke_transfer_webhooks() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    WITH revoked AS (
        UPDATE webhook_delivery SET status = 'revoked', next_retry_at = NULL, updated_at = NOW()
        WHERE transfer_id = OLD.id AND status <> 'revoked'
        RETURNING endpoint_id, chain_network_id, task_key, event_id, payload, dispatch_started
    )
    INSERT INTO webhook_delivery (endpoint_id, chain_network_id, task_key, event_id, payload)
    SELECT endpoint_id, chain_network_id, task_key, 'revert:' || event_id,
           payload || jsonb_build_object('eventType', 'transfer.reverted', 'eventId', 'revert:' || event_id, 'revertsEventId', event_id)
    FROM revoked WHERE dispatch_started;
    RETURN OLD;
END;
$$;

CREATE OR REPLACE TRIGGER trg_revoke_transfer_webhooks AFTER DELETE ON chain_transfer
    FOR EACH ROW EXECUTE FUNCTION revoke_transfer_webhooks();
