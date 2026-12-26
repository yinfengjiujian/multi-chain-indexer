-- V2 全局转账幂等硬唯一索引：无论实时扫描还是历史回填、无论 task_key 是否相同，
-- 同一链网络内同一笔交易的同一事件定位符 (chain_network_id, transaction_id, event_index) 最多只能入库一次。
-- V2 global canonical transfer unique index preventing cross-task duplicates under concurrent live ingest and backfill.

CREATE UNIQUE INDEX IF NOT EXISTS uidx_chain_transfer_canonical_event
    ON chain_transfer (chain_network_id, transaction_id, event_index);
