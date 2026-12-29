# multi-chain-indexer

[English](README.en.md) | [中文](README.md)

[![CI](https://github.com/yinfengjiujian/multi-chain-indexer/actions/workflows/ci.yml/badge.svg)](https://github.com/yinfengjiujian/multi-chain-indexer/actions/workflows/ci.yml)

An extensible **multi-chain indexing platform in Go** using **`go-ethereum` and PostgreSQL**, built around **resumable cursors, confirmation lag, idempotent atomic writes, single-fetch multi-task fan-out, and `parentHash`-based reorg rollback with depth safety guards**.

---

## Why Build This? (If All Data Is Already On-Chain)

> **TL;DR: Blockchains store everything, but as an append-only ledger — not a queryable application database.**

Just like payment details exist inside Stripe/PayPal yet businesses still sync them into PostgreSQL, this platform acts as a **unified Web3 data layer**:

1. **Chains do not support efficient business queries**
   Node RPCs lack `WHERE`, `ORDER BY`, and secondary indexes — you cannot cheaply ask *"show the last 20 USDT transfers for address X"*. Persisting into PostgreSQL with keyset indexes keeps deep pagination in the **single-digit millisecond** range.
2. **Direct RPC reads are slow, expensive, and rate-limited**
   Letting end users hit Alchemy, Infura, or TronGrid directly quickly causes `429` throttling and high bills. Fetching **each block once, fanning out in memory, and serving reads from PostgreSQL** minimizes external RPC cost.
3. **Chains do not push notifications and can reorg**
   - **Proactive delivery**: Matching a `watched_address` atomically enqueues an **HMAC-SHA256 signed webhook** with exponential backoff retries (for deposits, order settlement, and alerts).
   - **Reorg delivery contract**: A `transfer` has an opaque `eventId` for that inclusion. A rollback voids unsent notifications; possibly sent ones generate `transfer.reverted` at the original endpoint, referencing `revertsEventId`. Consumers must deduplicate and persist reversal tombstones atomically with their ledger, even when a reversal arrives first. Re-inclusion gets a fresh ID. Stop old workers before migrating and restarting.
   - **Reliability**: Confirmation lag / native `finalized` heads, `parentHash` **reorg rollback with depth guards**, resumable cursors, and global unique constraints prevent missed or duplicated credits.
4. **Unified schema & API across heterogeneous chains**
   EVM (`0x` + JSON-RPC + logs), TRON (case-sensitive Base58 `T...` + HTTP API), and Solana (slots + instructions) are normalized into one `chain_transfer` schema and REST API so downstream services stay decoupled.

---

## Current Status

- **Phase 1 (EVM Sepolia Vertical Slice) complete — all legacy V1 code removed**:
  - `internal/config/yaml.go`: Layered YAML loading (`configs/config.yaml` → `configs/{test|production}.yaml`), `${ENV_VAR}` expansion, and fail-fast validation.
  - `internal/core/{model,ports,errors}`: Chain-agnostic models, `IngestStore` / `QueryStore` / `AdminStore` / `BackfillStore` / `GapStore` / `ChainAdapter` / `Scope` / `Decoder` contracts, and 8 sentinel errors (including `ErrHistoryPruned`).
  - `internal/engine/{registry,scope,runner,scheduler,backfill}`: Static registries, 4 built-in scopes (`full`/`contract`/`address`/`composite` + incremental `AddressScope` reloader), single-fetch multi-task fan-out `Ingestor` (with `resolveInitialStartBlock` wiring and `gap_policy: halt | skip_and_record`), `ErrReorgTooDeep` guard, concurrent fault-isolated multi-chain `Scheduler` (backs off cleanly on `4444`), and chain-agnostic `backfill.Worker` with `HistoryProviderRegistry` (`rpc_range` + `alchemy`, extensible to `trongrid`/`helius`), protected by a dedicated `backfill:<network>` advisory lock so `--mode=api` can also run backfill jobs safely without touching `indexer_cursor`.
  - `internal/chains/evm/{client,planner,scanner,decoder,mapper,finality,tokenmeta,blocktime,alchemy}`: Error classification (including EIP-4444 `4444` and `-32701`) & backoff retries, `FailoverClient` ordered multi-RPC failover (`rpc_urls` with cooldown and archive fallback), batched headers, on-demand native ETH scanning, range bisection, `erc20_transfer@v1` / `erc721_transfer@v1` / `native_transfer@v1` decoders, query plan merging, `finalized` head support, reorg depth guard, ERC-20 metadata resolver + enrichment worker (`tokenmeta`), binary-search timestamp-to-block resolver (`blocktime`), and rate-limited Alchemy history client (`alchemy`).
  - `internal/storage/{postgres,memory}` + `migrations/{001_init_core,002_platform_tables,003_backfill_jobs,004_sync_gaps,005_transfer_global_unique}.sql`: 7 core tables + 4 platform tables + `backfill_job` + `sync_gap` + global unique index `uidx_chain_transfer_canonical_event` (Chinese DB comments, `ON DELETE CASCADE`, `NUMERIC(78,0)`, keyset indexes, advisory locks, cross-task event identity deduplication, `EnsureNetwork`, `SyncTasks`, `AdminStore`, `BackfillStore`, and `GapStore`).
  - `internal/webhook/`: HMAC-SHA256 signing (`X-Indexer-Signature`), exponential backoff dispatcher, and DB-backed retry worker wired into graceful shutdown.
  - `internal/observability/{logging,metrics}`: `slog` text/json logger with URL redaction and zero-dependency Prometheus `/metrics` (including `indexer_rpc_failovers_total` and `indexer_sync_gaps_total`).
  - `internal/api`: Stdlib `net/http` server exposing `/healthz`, `/metrics`, HMAC-SHA256 login (`/api/v1/auth/*`), query endpoints (`/api/v1/{chains,status,tasks,transfers}`), admin CRUD (`/api/v1/{watched-addresses,webhooks,webhook-deliveries,failed-events}`), dual-mode backfill routes (`/api/v1/{backfill-config,backfill-jobs}`), and sync gap routes (`/api/v1/sync-gaps`).
  - `web/`: Modular **Vue 3 + `vue-router` + TypeScript + `viem`** admin console (11 views: login, overview, transfers, tasks, watched addresses, **RPC backfill**, **API backfill (Alchemy / TronGrid / Helius)**, webhooks, DLQ, **sync gaps**, and MetaMask wallet demo, with a dark-theme global chain switcher and Etherscan / TronScan / Solscan explorer links).
- **Phase 2 (TRON Nile & Mainnet Adapter) implemented & verified live alongside Ethereum**:
  - `internal/chains/tron/{address,client,finality,decoder,planner,scanner,tokenmeta,trongrid}`: stdlib Base58Check codec preserving casing, HTTP JSON-API client (genesis anti-mixup Nile `0xcd8690dc` / Mainnet `0x2b6653dc`, solidified head, `MinInterval` pacing, `429 Retry-After` & `suspended for N s` backoff, optional `TRON-PRO-API-KEY`), **automatic per-contract TronGrid `/v1/contracts/{addr}/events` push-down for 1–5 arbitrary TRC-20 contracts (with automatic 404 fallback)**, bounded `recentBlocks` cache, `tron/trc20_transfer@v1` & `tron/native_transfer@v1` decoders, failed-tx filtering, shared `tokenmeta.Worker` enrichment (`TRX/6` & `TRC-20`, classified as `ERC20`/`TRC20`/`SPL`), and `trongrid` `HistoryProvider` plugin.
- **Phase 3 (Solana Devnet Adapter) implemented & verified live on Devnet**:
  - `internal/chains/solana/{client,finality,planner,scanner,decoder,helius}`: stdlib JSON-RPC 2.0 client (`getGenesisHash` anti-mixup check, `confirmed`/`finalized` commitment, skipped-slot `-32007`/`-32009` handling, `maxSupportedTransactionVersion: 1` for v1 transactions, `MinInterval` pacing & `429` retries), `recentBlocks` cache, outer + CPI inner instruction extraction (`system` / `spl-token` / `spl-token-2022`), strict `meta.err != nil` failure filtering, case-sensitive Base58 (`token_type='SPL'`, `NATIVE -> SOL / 9`), and `helius` history provider plugin. Frontend updated with Solscan links and Helius backfill toggle.
- **Scaffolded for Later Phases**: `internal/engine/finality` and `api/{handler,router}`.

---

## Architecture

```mermaid
flowchart LR
    RPC["EVM JSON-RPC"] --> Client["chains/evm/client (Retry + Batch)"]
    Client --> Scanner["chains/evm/scanner (Bisect)"]
    Scanner --> Ingestor["engine/runner/Ingestor (Plan Merge + Fan-Out)"]
    Ingestor --> Scope["engine/scope + evm/decoder"]
    Ingestor -->|Atomic Tx| Store["storage/{postgres,memory}"]
    API["internal/api (net/http + Keyset + /metrics)"] --> Store
    API --> Client
```

### Repository Layout

```text
multi-chain-indexer/
├── cmd/indexer/                 # Split entrypoint: main.go / bootstrap.go / workers.go / adapters.go / backfill_adapter.go
├── configs/                     # config.yaml / test.yaml / production.yaml
├── internal/
│   ├── app/                     # Mode parsing, registry wiring, identity check & task binding
│   ├── config/                  # Layered YAML config loader & fail-fast validation
│   ├── core/{model,ports,errors}/
│   ├── engine/
│   │   ├── registry/            # Static Chain / Scope / Decoder registries
│   │   ├── scope/               # full / contract / address / composite + AddressReloader
│   │   ├── runner/              # Single-fetch multi-task fan-out Ingestor
│   │   ├── finality/            # [scaffold]
│   │   ├── scheduler/           # Multi-chain concurrent worker scheduler with error isolation (tested)
│   │   └── backfill/            # Dual-mode historical backfill worker (rpc_range + alchemy)
│   ├── chains/
│   │   ├── evm/{client,planner,scanner,decoder,mapper,finality,tokenmeta,blocktime,alchemy}/
│   │   ├── tron/                # address / client / finality / decoder / planner / scanner / trongrid
│   │   └── solana/              # client / finality / planner / scanner / decoder / helius (Devnet verified)
│   ├── storage/{postgres,memory}/
│   ├── api/                     # server.go + auth.go + admin.go + backfill.go + middleware/
│   ├── webhook/                 # HMAC-SHA256 signed webhook dispatcher & DB-backed worker
│   └── observability/{logging,metrics}/
├── migrations/                  # 001 ~ 005 idempotent SQL migrations + embed.go
├── scripts/                     # start-test.sh / start-prod.sh full-stack launch scripts
├── web/                         # Modular Vue 3 + vue-router + TypeScript + viem admin console
├── deployments/                 # [scaffold] test / production
├── tests/                       # integration/ (real PG tests) & fixtures/
└── docs/                        # Multi-chain architecture blueprint
```

---

## Quick Start

### Test vs Production Environments

| Environment | Config / Env File | PostgreSQL DB | API Port / Frontend | Launch Command |
| --- | --- | --- | --- | --- |
| **Test (Sepolia + Nile)** | `configs/test.yaml` + `.env` (`.env.example`) | `multi_chain_indexer` | `:18080` / `http://localhost:5173/` | `./scripts/start-test.sh` (or `--mode=api`) |
| **Production (ETH + TRON Mainnet)** | `configs/production.yaml` + `.env.production` (`.env.production.example`) | `multi_chain_indexer_prod` | `:28080` / `http://localhost:4173/` (preview) | `./scripts/start-prod.sh --preview` (serve `web/dist` behind Nginx in prod) |

### Option 1: Docker Compose (PostgreSQL + Indexer)

```bash
cp .env.example .env
# Optional: set SEPOLIA_RPC_URL in .env
docker compose up --build -d
```

### Option 2: Run Locally (In-Memory)

```bash
go test -count=1 -race -cover ./...
SEPOLIA_RPC_URL=https://ethereum-sepolia-rpc.publicnode.com TEST_DATABASE_DSN="" \
  go run ./cmd/indexer --config configs/test.yaml
```

### Verification Commands

```bash
gofmt -l .
go vet ./...
go test -count=1 -race -cover ./...
go build -o ./bin/multi-chain-indexer ./cmd/indexer
docker compose config -q
```

---

## REST API

| Endpoint | Description |
| --- | --- |
| `GET /healthz` | Liveness check (public) |
| `GET /metrics` | Prometheus 0.0.4 text-format metrics (public) |
| `POST /api/v1/auth/login` | Admin login returning HMAC-SHA256 bearer token (test default: `admin` / `admin123`) |
| `GET /api/v1/auth/me` | Verify current bearer token and return username |
| `GET /api/v1/chains` | List all registered chain networks (`?network=` switches active chain) |
| `GET /api/v1/status?network=` | Network cursor tip, chain head & lag |
| `GET /api/v1/tasks?network=` | Task declarations, per-task cursor heights & reorg counts |
| `GET /api/v1/transfers?network=&task_key=&token=&address=&limit=&cursor_block=&cursor_id=` | Keyset pagination; `task_key` matches any recorded task. `taskKey` is the first writer; `taskKeys` lists all recorded matches. Migration 006 can recover only the first writer for old data; replay adds other matches. |
| `GET/POST /api/v1/watched-addresses`, `PATCH/DELETE /api/v1/watched-addresses/{id}` | Manage watched addresses (hot-reloaded by `AddressReloader`) |
| `GET/POST /api/v1/webhooks`, `PATCH/DELETE /api/v1/webhooks/{id}` | Manage webhook endpoints (stores `secretEnvKey` only) |
| `GET /api/v1/webhook-deliveries`, `POST /api/v1/webhook-deliveries/{id}/retry` | Inspect delivery audit log and retry failed rows |
| `GET /api/v1/failed-events`, `POST /api/v1/failed-events/{id}/status` | Inspect DLQ rows and update status (`open`/`ignored`/`replayed`) |
| `GET /api/v1/backfill-config`, `GET/POST /api/v1/backfill-jobs`, `POST /api/v1/backfill-jobs/{id}/cancel` | Manage dual-mode backfill jobs (`rpc_range` and `alchemy`) |
| `GET /api/v1/sync-gaps`, `POST /api/v1/sync-gaps/{id}/status` | Inspect sync gaps (pruned history ranges) and update status (`open`/`backfilling`/`resolved`/`ignored`) |

### Optional Environment Variables (Backfill & TRON Nile)

- `ALCHEMY_SEPOLIA_RPC_URL`: Sepolia full-history backfill endpoint (leave empty to disable Alchemy mode).
- `ALCHEMY_MAINNET_RPC_URL`: Ethereum Mainnet full-history backfill endpoint (strictly isolated per network, no generic fallback).
- `TRON_NILE_RPC_URL`: TRON Nile HTTP API endpoint (public keyless option: `https://nile.trongrid.io`).
- `TRON_NILE_API_KEY` (optional): TronGrid API key sent via `TRON-PRO-API-KEY` header to avoid keyless IP rate limits.

### `start_block` & Resumable Cursor Rules (EVM / TRON Shared)

All chain families share the same `resolveInitialStartBlock` + `indexer_cursor` rules:
- **`start_block: 0` (default)**: when no cursor exists in `indexer_cursor`, start from the **latest safe head** (EVM confirmation/finalized head; TRON solidified head).
- **`start_block: > 0`**: on first run with no cursor, start at that height (the minimum non-zero `start_block` across enabled tasks on the chain).
- **Restarts with an existing cursor**: always resume from `last_scanned_height + 1` in `indexer_cursor`; changing `start_block` later will **never** rewind an existing cursor.
- **Filling older ranges**: use Backfill jobs (auto-deduplicated without touching `indexer_cursor`), or clear the network's `indexer_cursor` rows in test environments before restarting.

### Automatic Cross-Task Backfill Deduplication

`SaveBackfillBatch` automatically skips transfers already persisted by any live task while preserving `task_key` for traceability:
- **EVM logs**: ERC-20/721 transfers use the block-wide `logIndex`, not the amount or addresses. If Alchemy supplies no explicit log position, the client matches the transaction receipt and fails the page if no unique match exists. Both write orders use `(chain_network_id, transaction_id, event_index)`.
- **Native EVM transfers**: external sends use `tx`; internal traces retain their individual `alc:<uniqueId>`. Legacy opaque IDs cannot suppress canonical logs. Existing opaque rows require receipt reconciliation rather than automatic merging.

---

## RPC Node Selection, Free-Tier Limits & Collection Strategy

### 1. Real-World Free-Tier Boundaries Across Chains

| Chain | Block / Slot Time | Testnet (Free) | Mainnet Full-Block Scan (Free Key) | Best Use of Free Keys on Mainnet |
| --- | --- | --- | --- | --- |
| **ETH** | ~12s / block | ✅ Sepolia smooth | ✅ **Alchemy Free tier holds steady** (`ERC-20 + ERC-721`, `batch_size: 10`) | Full token scan + per-address backfill (keep native ETH off to save CUs) |
| **TRON** | ~3s / block | ✅ Nile smooth (`TRX + TRC-20`) | ⚠️ Native `TRX` OK; full `TRC-20` hits `suspended for 30 s` (400+ receipts/block) | Native `TRX` scan or per-address `TRC-20` backfill; paid node for full `TRC-20` |
| **Solana** | ~0.4s / slot | ✅ Devnet smooth | ❌ Public nodes throttle aggressively (1,000–3,000 txs/slot) | Devnet full validation + mainnet per-address/Mint queries (Alchemy / Helius) |

> **Observed Alchemy Mainnet Usage (Free 30M CUs/month)**:
> - Ingesting **191 finalized blocks / 65,785 ERC-20 & NFT transfers + enriching 420+ token metadata entries** consumed only **~43K CUs** (peak `64.7 / 500 CU/s`).
> - Public nodes such as `ethereum-rpc.publicnode.com` allow only 1-block unrestricted `eth_getLogs` and prune older history; failover to `ALCHEMY_MAINNET_RPC_URL` handles `-32701` and `4444` automatically.

### 2. Choosing a Strategy by Watched Address Count

> **Few addresses (< 50): query per address. Many addresses (500–10,000+): scan blocks + filter in memory (`O(1)`).**

| Watched Address Scale | Recommended Mode | Why |
| --- | --- | --- |
| **1 – 50** | **Per-address API polling / backfill** | `alchemy_getAssetTransfers`, TronGrid `/v1/accounts/{addr}/transactions/trc20`, or Solana `getSignaturesForAddress` skip 99%+ unrelated txs — **free keys cover all three mainnets** |
| **500 – 10,000+** | **Full-block scan + in-memory `AddressScope` filter** | Polling 10,000 addresses every minute takes **14.4M requests/day**; scanning each block once and filtering against an in-memory map (< 1 MB for 10K addresses) keeps **RPC cost flat even at 100K+ addresses** |
| **Mixed (cold/hot)** | **Active addresses hot + dormant cold sweep** | Poll only active deposit addresses frequently and reconcile idle accounts on a slow schedule |

> **Production Note**: For 24/7 full-block mainnet ingestion on **TRON TRC-20** or **Solana**, use a commercial provider (TronGrid Pro / QuickNode / GetBlock / Chainstack / Helius) or a dedicated node, and always isolate **mainnet vs testnet API keys and databases**.

---

## Design Docs

- [Multi-Chain Architecture Blueprint](docs/MULTI_CHAIN_BLUEPRINT.md) (Chinese)
