# multi-chain-indexer

[English](README.en.md) | [中文](README.md)

[![CI](https://github.com/yinfengjiujian/multi-chain-indexer/actions/workflows/ci.yml/badge.svg)](https://github.com/yinfengjiujian/multi-chain-indexer/actions/workflows/ci.yml)

An extensible **multi-chain indexing platform in Go** using **`go-ethereum` and PostgreSQL**. The **Ethereum Sepolia ERC-20** vertical slice is up and running with **resumable sync cursors, confirmation lag, idempotent writes, and atomic `parentHash`-based reorg rollback**, while the repository is evolving toward the V2 multi-chain architecture (**EVM / TRON / Solana**) with `Scope` filtering and versioned `Decoder` registries.

---

## Current Status

- **Working (V1 Vertical Slice)**: Environment-based config, Sepolia RPC client and ERC-20 `Transfer` decoding, single-task confirmation-buffered sync loop with reorg rollback, PostgreSQL & in-memory stores (embedded `migrations/001_init.sql`), and stdlib `net/http` query/health API.
- **Completed (V2 Foundation)**: Chain-agnostic models/interfaces/sentinel errors in `internal/core/{model,ports,errors}`, static registries in `internal/engine/registry` (`ChainRegistry`, `ScopeRegistry`, `DecoderRegistry`), full V2 package/directory skeleton, and YAML config templates in `configs/{config,test,production}.yaml`.
- **Scaffolded (Pending Implementation)**: `internal/app`, YAML config loading, `internal/engine/{scope,finality,scheduler,backfill}`, split EVM subpackages (`client/planner/scanner/decoder/mapper/finality`), `api/{handler,middleware,router}`, `webhook`, `observability/*`, and Phase 2/3 `chains/{tron,solana}`.

---

## Architecture

### Current Runtime Flow

```mermaid
flowchart LR
    RPC["Ethereum Sepolia RPC"] -->|Headers / FilterLogs| Chain["internal/chains/evm (ethclient + ABI Decode)"]
    Chain --> Indexer["internal/engine/runner (Backfill + Confirmations + Reorg)"]
    Indexer -->|Atomic Tx| Store["internal/storage/{postgres,memory}"]
    API["internal/api (net/http REST)"] --> Store
    API --> Chain
    Client["Apps / Analytics"] --> API
```

### Repository Layout (V2 Target Skeleton)

```text
multi-chain-indexer/
├── cmd/indexer/                 # Entrypoint (current V1 wiring)
├── configs/                     # config / test / production YAML templates (not wired yet)
├── internal/
│   ├── app/                     # [scaffold] Application wiring & startup checks
│   ├── config/                  # Environment-based config loader
│   ├── core/
│   │   ├── model/               # Unified V2 models + V1 Block/TransferEvent types
│   │   ├── ports/               # V2 contracts + V1 ChainClient/Store interfaces
│   │   └── errors/              # Shared sentinel error categories
│   ├── engine/
│   │   ├── registry/            # Static Chain / Scope / Decoder registries
│   │   ├── runner/              # Confirmation-lagged sync & parentHash reorg rollback
│   │   ├── scope/               # [scaffold] Built-in scopes (full/contract/address/composite)
│   │   ├── finality/            # [scaffold] Shared reorg depth guard & finality coordinator
│   │   ├── scheduler/           # [scaffold] Multi-network, multi-task scheduler
│   │   └── backfill/            # [scaffold] Isolated low-rate historical backfill worker
│   ├── chains/
│   │   ├── evm/                 # ethclient.go + [scaffold] client/planner/scanner/decoder/mapper/finality
│   │   ├── tron/                # [reserved] Phase 2 TRON adapter
│   │   └── solana/              # [reserved] Phase 3 Solana adapter
│   ├── storage/
│   │   ├── postgres/            # pgx/v5 PostgreSQL store (uses embedded migrations/)
│   │   └── memory/              # In-memory store for tests & dry runs
│   ├── api/                     # server.go (net/http) + [scaffold] handler/middleware/router
│   ├── webhook/                 # [scaffold] Watched-address webhook delivery & retries
│   └── observability/           # [scaffold] logging / metrics
├── migrations/                  # Embedded idempotent SQL (001_init.sql + embed.go)
├── deployments/                 # [scaffold] test / production deployment notes
├── tests/                       # [scaffold] integration / fixtures directories
└── docs/                        # Architecture design, data model spec & roadmap
```

---

## Key Features (Implemented)

- **Standard ERC-20 `Transfer` Indexing**: Filters `keccak256("Transfer(address,address,uint256)")`, ignoring ERC-721 (4 topics) and `Removed` logs.
- **Confirmation Lag & Resumable Cursors**: Tracks `latest - CONFIRMATIONS` and persists progress in `sync_cursors` for seamless restarts.
- **Idempotent Storage**: Primary key `(block_number, log_index)` with `ON CONFLICT DO NOTHING` and `NUMERIC(78, 0)` for exact `uint256` precision.
- **Automatic Reorg Detection & Rollback**: Verifies tip and `parentHash` continuity against the canonical chain; on mismatch, walks back to the common ancestor and deletes forked blocks in one transaction (`ON DELETE CASCADE` clears orphaned transfers), then re-indexes the canonical branch.
- **Cleanly Testable**: Abstracted `ports.ChainClient` and `ports.Store` interfaces with an in-memory store for fast `-race` unit testing without external services.

---

## Quick Start

### Option 1: Docker Compose (PostgreSQL + Indexer)

```bash
cp .env.example .env
# Optional: set your Sepolia RPC_URL (Alchemy/Infura) and CONTRACT_ADDRESSES in .env
docker compose up --build -d
```

### Option 2: Run Locally (In-Memory Dry Run)

```bash
go test -count=1 -race -cover ./...
RPC_URL=https://ethereum-sepolia-rpc.publicnode.com DATABASE_URL="" go run ./cmd/indexer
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

## REST API (Current)

| Endpoint | Description |
|---|---|
| `GET /healthz` | Liveness check |
| `GET /status` | Sync cursor, indexed block/transfer counts, chain head & lag |
| `GET /transfers?token=&address=&limit=&offset=` | Paginated ERC-20 transfer history |
| `GET /address/{address}/transfers?token=&limit=&offset=` | Transfers involving a specific address |

---

## Design Docs

- [Architecture Design (V2)](docs/ARCHITECTURE_DESIGN.md) (Chinese)
- [Data Model & API Spec (V2)](docs/DATA_MODEL_SPEC.md) (Chinese)
- [Multi-Chain Blueprint](docs/MULTI_CHAIN_BLUEPRINT.md) (Chinese)
