# multi-chain-indexer

[English](README.en.md) | [中文](README.md)

[![CI](https://github.com/yinfengjiujian/multi-chain-indexer/actions/workflows/ci.yml/badge.svg)](https://github.com/yinfengjiujian/multi-chain-indexer/actions/workflows/ci.yml)

基于 **Go + `go-ethereum` + PostgreSQL** 构建的可扩展多链数据索引平台，聚焦 **断点续扫游标、确认数缓冲、幂等落库、单链一次采集内存扇出、`parentHash` Reorg 自动回滚与深度安全阀**。

---

## 当前状态

- **Phase 1（EVM Sepolia 闭环）已全部落地并移除所有 V1 兼容代码**：
  - `internal/config/yaml.go`：分层 YAML 加载（`configs/config.yaml` → `configs/{test|production}.yaml`）、`${ENV_VAR}` 展开与 Fail-Fast 强校验。
  - `internal/core/{model,ports,errors}`：跨链统一模型、`IngestStore` / `QueryStore` / `AdminStore` / `BackfillStore` / `GapStore` / `ChainAdapter` / `Scope` / `Decoder` 接口与 8 类哨兵错误（含 `ErrHistoryPruned`）。
  - `internal/engine/{registry,scope,runner,scheduler,backfill}`：静态注册表、4 个内置 Scope（`full`/`contract`/`address`/`composite` + `AddressScope` 增量热加载 `reload.go`）、单链多任务扇出 `Ingestor`（含 `resolveInitialStartBlock` 起步高度接线、`gap_policy: halt | skip_and_record` 缺口策略）、`ErrReorgTooDeep` 安全阀、多链并发隔离 `Scheduler`（遇 `4444` 裁剪历史退避告警）与双模式独立历史回填 `backfill.Worker`（RPC 区间 + 插件化 `HistoryProviderRegistry`，专用 `backfill:<network>` 建议锁保护，支持 `--mode=api` 独立执行回填且不触碰 `indexer_cursor`）。
  - `internal/chains/evm/{client,planner,scanner,decoder,mapper,finality,tokenmeta,blocktime,alchemy}`：错误分类（含 EIP-4444 `4444` / `-32701`）与退避重试、`FailoverClient` 主备多 RPC 故障切换（`rpc_urls` 冷却与归档兜底）、批量拉头、原生 ETH 按需扫描、二分拆批、`erc20_transfer@v1` / `erc721_transfer@v1` / `native_transfer@v1` 解码、查询计划合并（分离原生全扫与日志合约白名单）、`finalized` 标签、回滚深度保护、ERC-20 元信息解析与 Worker（`tokenmeta`）、时间戳二分换算高度（`blocktime`）及限速 Alchemy 全历史客户端（`alchemy`）。
  - `internal/storage/{postgres,memory}` + `migrations/{001_init_core,002_platform_tables,003_backfill_jobs,004_sync_gaps,005_transfer_global_unique}.sql`：7 张核心表 + 4 张平台扩展表 + `backfill_job` 回填任务表 + `sync_gap` 同步缺口表 + `uidx_chain_transfer_canonical_event` 全局硬唯一索引（纯中文表/字段注释、`ON DELETE CASCADE`、`NUMERIC(78,0)`、Keyset 组合索引、Advisory Lock、全局双向 `alc:` 防重遇重复静默跳过、`EnsureNetwork` 防混库校验、`SyncTasks`、`AdminStore`、`BackfillStore` 与 `GapStore`）。
  - `internal/webhook/`：HMAC-SHA256 签名（`X-Indexer-Signature`）、指数退避重试投递器与 DB 持久化队列 Worker（均已接入优雅停机）。
  - `internal/observability/{logging,metrics}`：`slog` text/json + URL 脱敏、零依赖 Prometheus 文本格式 `/metrics`（含 `indexer_rpc_failovers_total`、`indexer_sync_gaps_total`）。
  - `internal/api`：纯标准库 `net/http` 提供 `/healthz`、`/metrics`、HMAC-SHA256 登录鉴权（`/api/v1/auth/*`）、查询接口（`/api/v1/{chains,status,tasks,transfers}`）、管理 CRUD（`/api/v1/{watched-addresses,webhooks,webhook-deliveries,failed-events}`）、双模式回填接口（`/api/v1/{backfill-config,backfill-jobs}`）以及同步缺口接口（`/api/v1/sync-gaps`）。
  - `web/`：模块化 **Vue 3 + `vue-router` + TypeScript + `viem`** 管理后台（共 9 个视图：登录、概览、转账流水、任务与游标、监听地址、**补历史 (RPC)**、**补历史 (Alchemy)**、Webhook 管理、死信队列、钱包演示）。
- **待扩展模块（占位骨架）**：`internal/engine/finality`、`api/{handler,router}`、`chains/solana`（Phase 3）。
- **Phase 2（TRON Nile 异构链适配器）已实现并通过实链只读验收**：
  - `internal/chains/tron/{address,client,finality,decoder,planner,scanner,trongrid}`：纯标准库 Base58Check 编解码（严格保留大小写）、全节点 HTTP JSON-API 客户端（创世防混库 `0xcd8690dc`、`/walletsolidity/getnowblock` 固化高度、可选 `TRON-PRO-API-KEY`）、`tron/trc20_transfer@v1` 与 `tron/native_transfer@v1` 解码器、失败交易过滤与 `trongrid` 历史回填插件（自动补齐 TRC-20 缺失的区块高度）。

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
├── cmd/indexer/                 # 拆分入口：main.go / bootstrap.go / workers.go / adapters.go / backfill_adapter.go
├── configs/                     # config.yaml / test.yaml / production.yaml
├── internal/
│   ├── app/                     # 启动模式、注册表装配、网络身份校验与任务绑定
│   ├── config/                  # 分层 YAML 加载与 Fail-Fast 校验
│   ├── core/{model,ports,errors}/
│   ├── engine/
│   │   ├── registry/            # Chain / Scope / Decoder 静态注册表
│   │   ├── scope/               # full / contract / address / composite + AddressReloader
│   │   ├── runner/              # 单链一次采集内存扇出 Ingestor
│   │   ├── finality/            # [占位]
│   │   ├── scheduler/           # 多链并发 Worker 调度与故障隔离（含单测）
│   │   └── backfill/            # 双模式历史回填 Worker（rpc_range + alchemy，不改主游标）
│   ├── chains/
│   │   ├── evm/{client,planner,scanner,decoder,mapper,finality,tokenmeta,blocktime,alchemy}/
│   │   ├── tron/                # address / client / finality / decoder / planner / scanner / trongrid
│   │   └── solana/              # [预留] Phase 3
│   ├── storage/{postgres,memory}/
│   ├── api/                     # server.go + auth.go + admin.go + backfill.go + middleware/
│   ├── webhook/                 # HMAC-SHA256 签名投递与 DB 队列重试 Worker
│   └── observability/{logging,metrics}/
├── migrations/                  # 001 ~ 005 幂等建表/索引 SQL + embed.go
├── scripts/                     # start-test.sh / start-prod.sh 前后端一键启停脚本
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
| `GET/POST /api/v1/watched-addresses`、`PATCH/DELETE /api/v1/watched-addresses/{id}` | 监听地址增删改查与启停（供 `AddressReloader` 热加载） |
| `GET/POST /api/v1/webhooks`、`PATCH/DELETE /api/v1/webhooks/{id}` | Webhook 端点配置（仅存 `secretEnvKey` 环境变量名） |
| `GET /api/v1/webhook-deliveries`、`POST /api/v1/webhook-deliveries/{id}/retry` | Webhook 投递审计日志查询与失败一键重试 |
| `GET /api/v1/failed-events`、`POST /api/v1/failed-events/{id}/status` | 死信队列（DLQ）查询与 `open`/`ignored`/`replayed` 状态流转 |
| `GET /api/v1/backfill-config`、`GET/POST /api/v1/backfill-jobs`、`POST /api/v1/backfill-jobs/{id}/cancel` | 双模式历史回填（`rpc_range` 高度/时间区间、`alchemy` 创世至今）管理与状态查询 |
| `GET /api/v1/sync-gaps`、`POST /api/v1/sync-gaps/{id}/status` | 同步缺口（`4444` 裁剪历史区间）查询与 `open`/`backfilling`/`resolved`/`ignored` 状态更新 |

### 可选环境变量（历史回填与 TRON Nile）

- `ALCHEMY_SEPOLIA_RPC_URL`：仅用于 Sepolia 测试网全历史回填（留空则仅禁用 Alchemy 页面提交）。
- `ALCHEMY_MAINNET_RPC_URL`：仅用于 Ethereum 主网全历史回填（与测试网严格隔离，无跨网兜底）。
- `TRON_NILE_RPC_URL`：TRON Nile 测试网 HTTP API 地址（公开免 Key 可填 `https://nile.trongrid.io`）。
- `TRON_NILE_API_KEY`（可选）：TronGrid API Key，配置后自动附加 `TRON-PRO-API-KEY` 请求头避免触发免费 IP 限流。

### 起始区块 `start_block` 与断点续扫规则（ETH / TRON 通用）

所有链家族共用同一套 `resolveInitialStartBlock` + `indexer_cursor` 游标逻辑：
- **`start_block: 0`（默认）**：数据库 `indexer_cursor` 尚无该链游标时，从**最新安全块**开始采集（EVM 为确认缓冲/finalized 头，TRON 为 solidified 固化块）。
- **`start_block: > 0`**：首次无游标时从指定高度开始（同一条链开启多个任务时，取所有启用任务中**最小的非零 `start_block`**）。
- **已有游标后重启**：**永远优先从数据库 `indexer_cursor` 记录的 `last_scanned_height + 1` 继续追到最新安全块**，不会因为修改 `start_block` 而倒退重扫。
- **想补老区间怎么办**：不要动主游标，直接使用管理后台「补历史 (RPC / Alchemy)」回填（会自动去重合并）；测试库若确实想彻底重扫，需先清空对应链在 `indexer_cursor` 中的记录后再重启。

### 补历史自动去重说明

两种回填模式在 `SaveBackfillBatch` 入库前**都会自动与实时扫描已入库的数据合并去重**（不重复存储同一笔转账，同时保留 `task_key` 用于来源追溯）：
- **标准日志 / 原生转账（RPC 区间 & Alchemy `external`/`erc20`/`erc721`）**：Alchemy 的 `uniqueId` 自动归一化为真实 `logIndex` 或 `"tx"`，跨任务按 `(chain_network_id, transaction_id, event_index)` 自动去重。
- **内部转账等无标准日志序号记录（`alc:` 前缀）**：按 `(chain_network_id, transaction_id, token_id, from_address, to_address, amount, transfer_type)` 业务五元组自动兜底去重。

---

## 设计文档

- [多链架构总体设计蓝图](docs/MULTI_CHAIN_BLUEPRINT.md)
