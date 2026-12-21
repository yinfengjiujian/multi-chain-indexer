# multi-chain-indexer

[English](README.en.md) | [中文](README.md)

[![CI](https://github.com/yinfengjiujian/multi-chain-indexer/actions/workflows/ci.yml/badge.svg)](https://github.com/yinfengjiujian/multi-chain-indexer/actions/workflows/ci.yml)

基于 **Go + `go-ethereum` + PostgreSQL** 的轻量级 **EVM 链上 ERC-20 事件索引器**（默认对接 **Ethereum Sepolia 测试网**），核心能力包括：**断点续扫游标、确认数缓冲、幂等落库、`parentHash` 分叉重组（Reorg）自动回滚重扫**。

---

## 架构

```mermaid
flowchart LR
    RPC["Ethereum Sepolia RPC"] -->|Header / FilterLogs| Chain["internal/chains/evm (ethclient + ABI Decode)"]
    Chain --> Indexer["internal/engine/runner (Backfill + Confirmations + Reorg)"]
    Indexer -->|Atomic Tx| Store["internal/storage/{postgres,memory}"]
    API["internal/api (net/http REST)"] --> Store
    API --> Chain
    User["Client / Explorer"] --> API
```

---

## 核心特性

- **标准 ERC-20 `Transfer` 解码**：解析 `keccak256("Transfer(address,address,uint256)")` 日志，自动跳过 ERC-721（4 个 topics）与已回滚（`Removed`）日志。
- **确认数缓冲 + 断点续扫**：仅追到 `latest - CONFIRMATIONS` 安全头；游标保存在 `sync_cursors` 表，重启后无缝续扫。
- **幂等防重**：`erc20_transfers` 以 `(block_number, log_index)` 作为主键并配合 `ON CONFLICT DO NOTHING`。
- **Reorg 自动检测与回滚**：每次续扫校验本地游标块哈希与链上规范哈希；一旦分叉，向上回溯共同祖先并在单个事务中 `DELETE FROM blocks WHERE number >= forkBlock`（`ON DELETE CASCADE` 级联清理事件），随后重扫正确分支。
- **可测性强**：抽象 `ports.ChainClient` 与 `ports.Store` 接口，内置 `MemoryStore`，无需真实 RPC 或数据库即可运行 `-race` 单测。

---

## 快速启动

### 方式 1：Docker Compose（一键起 PostgreSQL + Indexer）

```bash
cp .env.example .env
# 如需指定 Alchemy / Infura Sepolia RPC 或合约地址，编辑 .env
docker compose up --build -d
```

查询接口：
```bash
curl http://127.0.0.1:18080/healthz
curl http://127.0.0.1:18080/status
curl "http://127.0.0.1:18080/transfers?limit=20"
curl "http://127.0.0.1:18080/address/0x你的地址/transfers?limit=20"
```

### 方式 2：本地 Go 直接试跑（内存模式）

```bash
go test -count=1 -race ./...
RPC_URL=https://ethereum-sepolia-rpc.publicnode.com DATABASE_URL="" go run ./cmd/indexer
```

---

## REST API

| 接口 | 说明 |
|---|---|
| `GET /healthz` | 存活检查 |
| `GET /status` | 同步游标、已索引区块与转账数量、链头高度与延迟 |
| `GET /transfers?token=&address=&limit=&offset=` | 按代币或地址筛选分页查询 ERC-20 转账记录 |
| `GET /address/{address}/transfers?token=&limit=&offset=` | 查询指定地址参与的转账记录 |
