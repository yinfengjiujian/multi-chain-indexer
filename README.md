# multi-chain-indexer

[English](README.en.md) | [中文](README.md)

[![CI](https://github.com/yinfengjiujian/multi-chain-indexer/actions/workflows/ci.yml/badge.svg)](https://github.com/yinfengjiujian/multi-chain-indexer/actions/workflows/ci.yml)

基于 **Go + `go-ethereum` + PostgreSQL** 构建的可扩展多链数据索引平台。当前已跑通 **Ethereum Sepolia ERC-20** 闭环，核心能力包括：**断点续扫游标、确认数缓冲、幂等落库、`parentHash` 分叉重组（Reorg）自动回滚重扫**；同时正按 V2 顶层架构演进至多链（EVM / TRON / Solana）、多任务 `Scope` 与版本化 `Decoder` 体系。

---

## 当前演进状态

- **已可用（V1 闭环）**：环境变量配置、Sepolia RPC 与 ERC-20 `Transfer` 解码、单任务确认数追块与 Reorg 回滚、PostgreSQL / Memory 双存储（嵌入式 `migrations/001_init.sql`）、标准库 `net/http` 查询与健康检查 API。
- **已完成（V2 基础契约）**：`internal/core/{model,ports,errors}` 跨链统一模型/接口/哨兵错误、`internal/engine/registry` 静态注册表（`ChainRegistry`、`ScopeRegistry`、`DecoderRegistry`）、完整 V2 目录与包骨架、`configs/{config,test,production}.yaml` 配置模板。
- **待填充（占位骨架）**：`internal/app`、YAML 配置加载、`internal/engine/{scope,finality,scheduler,backfill}`、EVM 子包拆分（`client/planner/scanner/decoder/mapper/finality`）、`api/{handler,middleware,router}`、`webhook`、`observability/*`，以及后续 Phase 2/3 的 `chains/{tron,solana}`。

---

## 架构

### 当前运行链路

```mermaid
flowchart LR
    RPC["Ethereum Sepolia RPC"] -->|Header / FilterLogs| Chain["internal/chains/evm (ethclient + ABI Decode)"]
    Chain --> Indexer["internal/engine/runner (Backfill + Confirmations + Reorg)"]
    Indexer -->|Atomic Tx| Store["internal/storage/{postgres,memory}"]
    API["internal/api (net/http REST)"] --> Store
    API --> Chain
    User["Client / Explorer"] --> API
```

### 目录结构（V2 目标骨架）

```text
multi-chain-indexer/
├── cmd/indexer/                 # 程序入口（当前 V1 装配）
├── configs/                     # config / test / production YAML 模板（尚未接入加载器）
├── internal/
│   ├── app/                     # [占位] 应用装配与启动校验
│   ├── config/                  # 环境变量配置加载
│   ├── core/
│   │   ├── model/               # 跨链统一模型 + V1 Block/TransferEvent 模型
│   │   ├── ports/               # V2 抽象契约 + V1 ChainClient/Store
│   │   └── errors/              # 统一哨兵错误分类
│   ├── engine/
│   │   ├── registry/            # Chain / Scope / Decoder 静态注册表
│   │   ├── runner/              # 确认数安全追块与 parentHash Reorg 回滚
│   │   ├── scope/               # [占位] 内置 Scope（full/contract/address/composite）
│   │   ├── finality/            # [占位] 通用 Reorg 安全阀与 Finality 协调
│   │   ├── scheduler/           # [占位] 多网络多任务调度器
│   │   └── backfill/            # [占位] 独立低速历史回填器
│   ├── chains/
│   │   ├── evm/                 # ethclient.go + [占位] client/planner/scanner/decoder/mapper/finality
│   │   ├── tron/                # [预留] Phase 2 TRON 适配器
│   │   └── solana/              # [预留] Phase 3 Solana 适配器
│   ├── storage/
│   │   ├── postgres/            # pgx/v5 PostgreSQL 存储实现（引用 migrations/）
│   │   └── memory/              # 单测与无库试跑用内存实现
│   ├── api/                     # server.go（net/http）+ [占位] handler/middleware/router
│   ├── webhook/                 # [占位] 地址监听 Webhook 投递与重试
│   └── observability/           # [占位] logging / metrics
├── migrations/                  # 嵌入式幂等建表 SQL（001_init.sql + embed.go）
├── deployments/                 # [占位] test / production 部署模板说明
├── tests/                       # [占位] integration / fixtures 目录说明
└── docs/                        # 顶层架构、数据模型规范与多链蓝图
```

---

## 核心特性（当前已实现）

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
go test -count=1 -race -cover ./...
RPC_URL=https://ethereum-sepolia-rpc.publicnode.com DATABASE_URL="" go run ./cmd/indexer
```

### 常用验证命令

```bash
gofmt -l .
go vet ./...
go test -count=1 -race -cover ./...
go build -o ./bin/multi-chain-indexer ./cmd/indexer
docker compose config -q
```

---

## REST API（当前）

| 接口 | 说明 |
|---|---|
| `GET /healthz` | 存活检查 |
| `GET /status` | 同步游标、已索引区块与转账数量、链头高度与延迟 |
| `GET /transfers?token=&address=&limit=&offset=` | 按代币或地址筛选分页查询 ERC-20 转账记录 |
| `GET /address/{address}/transfers?token=&limit=&offset=` | 查询指定地址参与的转账记录 |

---

## 设计文档

- [顶层架构设计说明书（V2）](docs/ARCHITECTURE_DESIGN.md)
- [数据模型与接口规范（V2）](docs/DATA_MODEL_SPEC.md)
- [多链扩展蓝图](docs/MULTI_CHAIN_BLUEPRINT.md)
