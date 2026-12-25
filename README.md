# multi-chain-indexer

[English](README.en.md) | [中文](README.md)

[![CI](https://github.com/yinfengjiujian/multi-chain-indexer/actions/workflows/ci.yml/badge.svg)](https://github.com/yinfengjiujian/multi-chain-indexer/actions/workflows/ci.yml)

基于 **Go + `go-ethereum` + PostgreSQL** 构建的可扩展多链数据索引平台，聚焦 **断点续扫游标、确认数缓冲、幂等落库、单链一次采集内存扇出、`parentHash` Reorg 自动回滚与深度安全阀**。

---

## 当前状态

- **Phase 1（EVM Sepolia 闭环）已全部落地并移除所有 V1 兼容代码**：
  - `internal/config/yaml.go`：分层 YAML 加载（`configs/config.yaml` → `configs/{test|production}.yaml`）、`${ENV_VAR}` 展开与 Fail-Fast 强校验。
  - `internal/core/{model,ports,errors}`：跨链统一模型、`IngestStore` / `QueryStore` / `ChainAdapter` / `Scope` / `Decoder` 接口与 6 类哨兵错误。
  - `internal/engine/{registry,scope,runner,scheduler}`：静态注册表、4 个内置 Scope（`full`/`contract`/`address`/`composite` + `AddressScope` 增量热加载 `reload.go`）、单链多任务扇出 `Ingestor`、`ErrReorgTooDeep` 安全阀与多链并发隔离 `Scheduler`（均含单测）。
  - `internal/chains/evm/{client,planner,scanner,decoder,mapper,finality,tokenmeta}`：错误分类与退避重试、JSON-RPC 批量拉头、原生 ETH 按需扫描（`BatchNativeTxEvents`）、二分拆批、`erc20_transfer@v1` / `erc721_transfer@v1` / `native_transfer@v1` 解码、查询计划合并（分离原生全扫与日志合约白名单）、`finalized` 标签、回滚深度保护与零额外依赖 ERC-20 元信息解析及后台自动补全 Worker（`tokenmeta`）。
  - `internal/storage/{postgres,memory}` + `migrations/{001_init_core,002_platform_tables}.sql`：7 张多链核心表 + 4 张平台扩展表（`watched_address` / `webhook_endpoint` / `webhook_delivery` / `failed_events`，纯中文表/字段注释、`ON DELETE CASCADE`、`NUMERIC(78,0)`、Keyset 组合索引、Advisory Lock、`EnsureNetwork` 防混库强校验、`SyncTasks` 任务落表与平台读写辅助方法）。
  - `internal/webhook/`：HMAC-SHA256 签名（`X-Indexer-Signature`）、指数退避重试投递器与 DB 持久化队列 Worker（均已接入 `main.go` 优雅停机）。
  - `internal/observability/{logging,metrics}`：`slog` text/json + URL 脱敏、零依赖 Prometheus 文本格式 `/metrics`。
  - `internal/api`：纯标准库 `net/http` 提供 `/healthz`、`/metrics`、HMAC-SHA256 登录鉴权（`/api/v1/auth/login`、`/api/v1/auth/me`）以及受保护的 `/api/v1/chains`、`/api/v1/status`、`/api/v1/tasks`、`/api/v1/transfers`（Keyset 游标分页，返回可选 `tokenSymbol`/`tokenDecimals`）。
  - `web/`：模块化 **Vue 3 + `vue-router` + TypeScript + `viem`** 管理后台（`types`/`utils`/`services`/`composables`/`router`/`layouts`/`components`/`views` 分层；含独立 `/login`、左侧菜单 4 视图、区块分布图、详情抽屉、Keyset 翻页、`BigInt` 精确金额格式化与 MetaMask 测试转账）。
- **待扩展模块（占位骨架）**：`internal/engine/{finality,backfill}`、`api/{handler,router}`、`chains/{tron,solana}`（Phase 2/3）。

---

## 架构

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

### 目录结构

```text
multi-chain-indexer/
├── cmd/indexer/                 # 程序入口（--mode=all|indexer|api --config=configs/test.yaml）
├── configs/                     # config.yaml / test.yaml / production.yaml
├── internal/
│   ├── app/                     # 启动模式、注册表装配、网络身份校验与任务绑定
│   ├── config/                  # 分层 YAML 加载与 Fail-Fast 校验
│   ├── core/{model,ports,errors}/
│   ├── engine/
│   │   ├── registry/            # Chain / Scope / Decoder 静态注册表
│   │   ├── scope/               # full / contract / address / composite
│   │   ├── runner/              # 单链一次采集内存扇出 Ingestor
│   │   ├── finality/            # [占位]
│   │   ├── scheduler/           # 多链并发 Worker 调度与故障隔离（含单测）
│   │   └── backfill/            # [占位]
│   ├── chains/
│   │   ├── evm/{client,planner,scanner,decoder,mapper,finality,tokenmeta}/
│   │   ├── tron/                # [预留] Phase 2
│   │   └── solana/              # [预留] Phase 3
│   ├── storage/{postgres,memory}/
│   ├── api/                     # server.go（/healthz /metrics /api/v1/*）+ auth.go + middleware/
│   ├── webhook/                 # HMAC-SHA256 签名投递与退避重试
│   └── observability/{logging,metrics}/
├── migrations/                  # 001_init_core.sql + 002_platform_tables.sql + embed.go
├── web/                         # Vue 3 + vue-router + TypeScript + viem 分层管理后台
├── deployments/                 # [占位] test / production
├── tests/                       # integration/（真实 PG 集成测试）与 fixtures/
└── docs/                        # 多链架构总体设计蓝图
```

---

## 快速启动

### 方式 1：Docker Compose（PostgreSQL + Indexer）

```bash
cp .env.example .env
# 按需修改 .env 中的 SEPOLIA_RPC_URL
docker compose up --build -d
```

### 方式 2：本地 Go 直接运行（内存模式）

```bash
go test -count=1 -race -cover ./...
SEPOLIA_RPC_URL=https://ethereum-sepolia-rpc.publicnode.com TEST_DATABASE_DSN="" \
  go run ./cmd/indexer --config configs/test.yaml
```

### 验证命令

```bash
gofmt -l .
go vet ./...
go test -count=1 -race -cover ./...
go build -o ./bin/multi-chain-indexer ./cmd/indexer
docker compose config -q
```

---

## REST API

| 接口 | 说明 |
| --- | --- |
| `GET /healthz` | 存活检查（公开） |
| `GET /metrics` | Prometheus 0.0.4 文本格式指标（公开） |
| `POST /api/v1/auth/login` | 后台登录，返回 HMAC-SHA256 Bearer Token（测试默认 `admin` / `admin123`） |
| `GET /api/v1/auth/me` | 校验当前 Token 并返回用户名 |
| `GET /api/v1/chains` | 列出当前已注册的全部链网络（`?network=` 支持多链切换） |
| `GET /api/v1/status?network=` | 当前网络游标高度、哈希、链头高度与延迟 |
| `GET /api/v1/tasks?network=` | 任务配置列表、各任务游标高度与累计 Reorg 回滚次数 |
| `GET /api/v1/transfers?network=&task_key=&token=&address=&limit=&cursor_block=&cursor_id=` | Keyset 游标分页查询解码后的转账记录 |

---

## 设计文档

- [多链架构总体设计蓝图](docs/MULTI_CHAIN_BLUEPRINT.md)
