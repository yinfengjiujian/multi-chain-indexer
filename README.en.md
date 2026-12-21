# multi-chain-indexer

[English](README.en.md) | [中文](README.md)

[![CI](https://github.com/yinfengjiujian/multi-chain-indexer/actions/workflows/ci.yml/badge.svg)](https://github.com/yinfengjiujian/multi-chain-indexer/actions/workflows/ci.yml)

A lightweight **EVM ERC-20 event indexer in Go** using **`go-ethereum` (`ethclient`) and PostgreSQL** (targeting **Ethereum Sepolia** by default). Built around production Web3 backend fundamentals: **resumable sync cursors, confirmation lag, idempotent writes, and atomic `parentHash`-based reorg rollback**.

---

## Architecture

```mermaid
flowchart LR
    RPC["Ethereum Sepolia RPC"] -->|Headers / FilterLogs| Chain["internal/chains/evm (ethclient + ABI Decode)"]
    Chain --> Indexer["internal/engine/runner (Backfill + Confirmations + Reorg)"]
    Indexer -->|Atomic Tx| Store["internal/storage/{postgres,memory}"]
    API["internal/api (net/http REST)"] --> Store
    API --> Chain
    Client["Apps / Analytics"] --> API
```

---

## Key Features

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
go test -count=1 -race ./...
RPC_URL=https://ethereum-sepolia-rpc.publicnode.com DATABASE_URL="" go run ./cmd/indexer
```

---

## REST API

| Endpoint | Description |
|---|---|
| `GET /healthz` | Liveness check |
| `GET /status` | Sync cursor, indexed block/transfer counts, chain head & lag |
| `GET /transfers?token=&address=&limit=&offset=` | Paginated ERC-20 transfer history |
| `GET /address/{address}/transfers?token=&limit=&offset=` | Transfers involving a specific address |
