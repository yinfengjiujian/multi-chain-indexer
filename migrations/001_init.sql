CREATE TABLE IF NOT EXISTS blocks (
    number      BIGINT PRIMARY KEY,
    hash        TEXT NOT NULL UNIQUE,
    parent_hash TEXT NOT NULL,
    timestamp   BIGINT NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS erc20_transfers (
    block_number BIGINT NOT NULL REFERENCES blocks(number) ON DELETE CASCADE,
    block_hash   TEXT NOT NULL,
    tx_hash      TEXT NOT NULL,
    tx_index     INTEGER NOT NULL,
    log_index    INTEGER NOT NULL,
    token        TEXT NOT NULL,
    from_addr    TEXT NOT NULL,
    to_addr      TEXT NOT NULL,
    amount_raw   NUMERIC(78, 0) NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (block_number, log_index)
);

CREATE INDEX IF NOT EXISTS idx_transfers_from ON erc20_transfers(from_addr, block_number DESC);
CREATE INDEX IF NOT EXISTS idx_transfers_to ON erc20_transfers(to_addr, block_number DESC);
CREATE INDEX IF NOT EXISTS idx_transfers_token ON erc20_transfers(token, block_number DESC);
CREATE INDEX IF NOT EXISTS idx_transfers_tx_hash ON erc20_transfers(tx_hash);

CREATE TABLE IF NOT EXISTS sync_cursors (
    name         TEXT PRIMARY KEY,
    last_block   BIGINT NOT NULL,
    last_hash    TEXT NOT NULL,
    reorg_events BIGINT NOT NULL DEFAULT 0,
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
