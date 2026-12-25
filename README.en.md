# multi-chain-indexer

[English](README.en.md) | [中文](README.md)

[![CI](https://github.com/yinfengjiujian/multi-chain-indexer/actions/workflows/ci.yml/badge.svg)](https://github.com/yinfengjiujian/multi-chain-indexer/actions/workflows/ci.yml)

An extensible **multi-chain indexing platform in Go** using **`go-ethereum` and PostgreSQL**, built around **resumable cursors, confirmation lag, idempotent atomic writes, single-fetch multi-task fan-out, and `parentHash`-based reorg rollback with depth safety guards**.

---

## Current Status

- **Phase 1 (EVM Sepolia Vertical Slice) complete — all legacy V1 code removed**:
  - `internal/config/yaml.go`: Layered YAML loading (`configs/config.yaml` → `configs/{test|production}.yaml`), `${ENV_VAR}` expansion, and fail-fast validation.
  - `internal/core/{model,ports,errors}`: Chain-agnostic models, `IngestStore` / `QueryStore` / `ChainAdapter` / `Scope` / `Decoder` contracts, and 6 sentinel errors.
  - `internal/engine/{registry,scope,runner,scheduler}`: Static registries, 4 built-in scopes (`full`/`contract`/`address`/`composite` + incremental `AddressScope` reloader in `reload.go`), single-fetch multi-task fan-out `Ingestor`, `ErrReorgTooDeep` guard, and concurrent fault-isolated multi-chain `Scheduler` (tested).
  - `internal/chains/evm/{client,planner,scanner,decoder,mapper,finality,tokenmeta}`: Error classification & backoff retries, batched headers, on-demand native ETH scanning (`BatchNativeTxEvents`), range bisection, `erc20_transfer@v1` / `erc721_transfer@v1` / `native_transfer@v1` decoders, query plan merging (preserving contract filters alongside native-only plans), `finalized` head support, reorg depth guard, and zero-extra-dependency ERC-20 metadata resolver + enrichment worker (`tokenmeta`).
  - `internal/storage/{postgres,memory}` + `migrations/{001_init_core,002_platform_tables}.sql`: 7 core multi-chain tables + 4 platform extension tables (`watched_address`, `webhook_endpoint`, `webhook_delivery`, `failed_events`; Chinese DB comments, `ON DELETE CASCADE`, `NUMERIC(78,0)`, keyset composite indexes, advisory lock, `EnsureNetwork` mismatch guard, `SyncTasks`, and platform persistence helpers).
  - `internal/webhook/`: HMAC-SHA256 signing (`X-Indexer-Signature`), exponential backoff dispatcher, and DB-backed retry worker wired into `main.go` graceful shutdown.
  - `internal/observability/{logging,metrics}`: `slog` text/json logger with URL redaction and zero-dependency Prometheus `/metrics`.
  - `internal/api`: Stdlib `net/http` server exposing `/healthz`, `/metrics`, HMAC-SHA256 login (`/api/v1/auth/login`, `/api/v1/auth/me`), and protected `/api/v1/chains`, `/api/v1/status`, `/api/v1/tasks`, `/api/v1/transfers` (keyset pagination with optional `tokenSymbol`/`tokenDecimals`).
  - `web/`: Modular **Vue 3 + `vue-router` + TypeScript + `viem`** admin console (`types`/`utils`/`services`/`composables`/`router`/`layouts`/`components`/`views`; standalone `/login`, sidebar with 4 views, block chart, detail drawer, keyset paging, precision-safe `BigInt` amount formatting, and MetaMask test tx).
- **Scaffolded for Later Phases**: `internal/engine/{finality,backfill}`, `api/{handler,router}`, and `chains/{tron,solana}` (Phase 2/3).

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
├── cmd/indexer/                 # Entrypoint (--mode=all|indexer|api --config=configs/test.yaml)
├── configs/                     # config.yaml / test.yaml / production.yaml
├── internal/
│   ├── app/                     # Mode parsing, registry wiring, identity check & task binding
│   ├── config/                  # Layered YAML config loader & fail-fast validation
│   ├── core/{model,ports,errors}/
│   ├── engine/
│   │   ├── registry/            # Static Chain / Scope / Decoder registries
│   │   ├── scope/               # full / contract / address / composite
│   │   ├── runner/              # Single-fetch multi-task fan-out Ingestor
│   │   ├── finality/            # [scaffold]
│   │   ├── scheduler/           # Multi-chain concurrent worker scheduler with error isolation (tested)
│   │   └── backfill/            # [scaffold]
│   ├── chains/
│   │   ├── evm/{client,planner,scanner,decoder,mapper,finality,tokenmeta}/
│   │   ├── tron/                # [reserved] Phase 2
│   │   └── solana/              # [reserved] Phase 3
│   ├── storage/{postgres,memory}/
│   ├── api/                     # server.go (/healthz /metrics /api/v1/*) + auth.go + middleware/
│   ├── webhook/                 # HMAC-SHA256 signed webhook dispatcher with backoff retries
│   └── observability/{logging,metrics}/
├── migrations/                  # 001_init_core.sql + 002_platform_tables.sql + embed.go
├── web/                         # Modular Vue 3 + vue-router + TypeScript + viem admin console
├── deployments/                 # [scaffold] test / production
├── tests/                       # integration/ (real PG tests) & fixtures/
└── docs/                        # Multi-chain architecture blueprint
```

---

## Quick Start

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
| `GET /api/v1/transfers?network=&task_key=&token=&address=&limit=&cursor_block=&cursor_id=` | Keyset-paginated decoded transfer history |

---

## Design Docs

- [Multi-Chain Architecture Blueprint](docs/MULTI_CHAIN_BLUEPRINT.md) (Chinese)
