# multi-chain-indexer

[English](README.en.md) | [中文](README.md)

[![CI](https://github.com/yinfengjiujian/multi-chain-indexer/actions/workflows/ci.yml/badge.svg)](https://github.com/yinfengjiujian/multi-chain-indexer/actions/workflows/ci.yml)

基于 **Go + `go-ethereum` + PostgreSQL** 构建的可扩展多链数据索引平台，聚焦 **断点续扫游标、确认数缓冲、幂等落库、单链一次采集内存扇出、`parentHash` Reorg 自动回滚与深度安全阀**。

---

## 为什么要做这个？（链上都能查，为什么还要自建索引平台？）

> **一句话总结：链上确实什么都有，但它只是一本按时间顺序记账的“流水账”，不是能直接给业务系统用的“数据库”。**

就像所有支付明细都在微信/支付宝账单里，但公司财务系统依然要把流水同步进自己的 PostgreSQL——这个项目做的就是 **Web3 版的统一数据中台**：

1. **链上没法按业务条件高速查询**
   链节点 RPC 没有 `WHERE`、`ORDER BY` 和二级索引，无法直接查询“某个地址过去半年收过哪些 USDT 转账，按时间倒序每页 20 条”。落库并建立 Keyset 组合索引后，百万/千万级翻页都能保持**毫秒级**响应。
2. **直接打 RPC 又慢、又贵、还易被限流**
   如果每个用户刷新页面都去请求 Alchemy / Infura / TronGrid，不仅延迟高、容易触发 `429` 限流，商业额度账单也会失控。索引器做到 **“每块只采集 1 次 → 内存扇出多任务 → 入库供业务高并发查询”**，把外部 RPC 成本压到最低。
3. **链上不会主动通知业务，还会分叉与漏单**
   - **主动推送**：命中监听地址（`watched_address`）时，同事务自动入队并以 **HMAC-SHA256 签名 Webhook** 推送并退避重试（充币上账、订单确认、告警联动）。
   - **重组通知协议**：`eventType=transfer` 表示本次入链，`eventId` 是不透明投递幂等键。链重组时，未开始发送的通知直接作废；可能已发送的通知向原端点追加 `transfer.reverted`，用 `revertsEventId` 引用原通知。接收方需原子记账、按 `eventId` 去重并持久保存撤销标记：即使撤销先到，也不能再处理迟到的原通知。重新入链会产生新的 `eventId`。升级前请先停旧 Worker，再迁移和启动。
   - **数据可靠**：内建确认数缓冲 / `finalized` 固化高度、`parentHash` **Reorg 自动回滚与深度安全阀**、断点续扫游标及全局硬唯一索引防重，避免漏单或重复入账。
4. **屏蔽多链差异，业务只对接一套模型与 API**
   以太坊是 `0x` + JSON-RPC + Log，波场是 `T...`（区分大小写 Base58）+ HTTP API，Solana 则是 Slot + 指令。本平台把异构链统一清洗为同一套 `chain_transfer` 表结构与 REST API，新增链时业务方几乎无需改代码。

---

## 当前状态

- **Phase 1（EVM Sepolia 闭环）已全部落地并移除所有 V1 兼容代码**：
  - `internal/config/yaml.go`：分层 YAML 加载（`configs/config.yaml` → `configs/{test|production}.yaml`）、`${ENV_VAR}` 展开与 Fail-Fast 强校验。
  - `internal/core/{model,ports,errors}`：跨链统一模型、`IngestStore` / `QueryStore` / `AdminStore` / `BackfillStore` / `GapStore` / `ChainAdapter` / `Scope` / `Decoder` 接口与 8 类哨兵错误（含 `ErrHistoryPruned`）。
  - `internal/engine/{registry,scope,runner,scheduler,backfill}`：静态注册表、4 个内置 Scope（`full`/`contract`/`address`/`composite` + `AddressScope` 增量热加载 `reload.go`）、单链多任务扇出 `Ingestor`（含 `resolveInitialStartBlock` 起步高度接线、`gap_policy: halt | skip_and_record` 缺口策略）、`ErrReorgTooDeep` 安全阀、多链并发隔离 `Scheduler`（遇 `4444` 裁剪历史退避告警）与双模式独立历史回填 `backfill.Worker`（RPC 区间 + 插件化 `HistoryProviderRegistry`，专用 `backfill:<network>` 建议锁保护，支持 `--mode=api` 独立执行回填且不触碰 `indexer_cursor`）。
  - `internal/chains/evm/{client,planner,scanner,decoder,mapper,finality,tokenmeta,blocktime,alchemy}`：错误分类（含 EIP-4444 `4444` / `-32701`）与退避重试、`FailoverClient` 主备多 RPC 故障切换（`rpc_urls` 冷却与归档兜底）、批量拉头、原生 ETH 按需扫描、二分拆批、`erc20_transfer@v1` / `erc721_transfer@v1` / `native_transfer@v1` 解码、查询计划合并（分离原生全扫与日志合约白名单）、`finalized` 标签、回滚深度保护、ERC-20 元信息解析与 Worker（`tokenmeta`）、时间戳二分换算高度（`blocktime`）及限速 Alchemy 全历史客户端（`alchemy`）。
  - `internal/storage/{postgres,memory}` + `migrations/{001_init_core,002_platform_tables,003_backfill_jobs,004_sync_gaps,005_transfer_global_unique}.sql`：7 张核心表 + 4 张平台扩展表 + `backfill_job` 回填任务表 + `sync_gap` 同步缺口表 + `uidx_chain_transfer_canonical_event` 全局硬唯一索引（纯中文表/字段注释、`ON DELETE CASCADE`、`NUMERIC(78,0)`、Keyset 组合索引、Advisory Lock、跨任务事件位置去重、`EnsureNetwork` 防混库校验、`SyncTasks`、`AdminStore`、`BackfillStore` 与 `GapStore`）。
  - `internal/webhook/`：HMAC-SHA256 签名（`X-Indexer-Signature`）、指数退避重试投递器与 DB 持久化队列 Worker（均已接入优雅停机）。
  - `internal/observability/{logging,metrics}`：`slog` text/json + URL 脱敏、零依赖 Prometheus 文本格式 `/metrics`（含 `indexer_rpc_failovers_total`、`indexer_sync_gaps_total`）。
  - `internal/api`：纯标准库 `net/http` 提供 `/healthz`、`/metrics`、HMAC-SHA256 登录鉴权（`/api/v1/auth/*`）、查询接口（`/api/v1/{chains,status,tasks,transfers}`）、管理 CRUD（`/api/v1/{watched-addresses,webhooks,webhook-deliveries,failed-events}`）、双模式回填接口（`/api/v1/{backfill-config,backfill-jobs}`）以及同步缺口接口（`/api/v1/sync-gaps`）。
  - `web/`：模块化 **Vue 3 + `vue-router` + TypeScript + `viem`** 管理后台（共 11 个视图：登录、概览、转账流水、任务与游标、监听地址、**补历史 (RPC)**、**补历史 (API：Alchemy / TronGrid / Helius)**、Webhook 管理、死信队列、**同步缺口**、钱包演示；顶部支持暗色多链切换下拉框、Etherscan / TronScan / Solscan 动态跳转与历史只读链查看）。
- **Phase 2（TRON Nile & Mainnet 异构链适配器）已实现并通过双测试网 + 双主网并行实链入库验收**：
  - `internal/chains/tron/{address,client,finality,decoder,planner,scanner,tokenmeta,trongrid}`：纯标准库 Base58Check 编解码（严格保留大小写）、全节点 HTTP JSON-API 客户端（创世防混库 Nile `0xcd8690dc` / Mainnet `0x2b6653dc`、固化高度、最小请求间隔限速、`429 Retry-After` 与 `suspended for N s` 退避、可选 `TRON-PRO-API-KEY`）、**1~5 个任意 TRC-20 合约自动下推 TronGrid `/v1/contracts/{addr}/events`（不支持时自动回退整块回执）**、`recentBlocks` 缓存防重复拉块、`tron/trc20_transfer@v1` 与 `tron/native_transfer@v1` 解码器、失败交易过滤、跨链复用 `tokenmeta.Worker`（自动补全 `TRX/6` 与 `TRC-20` 代币，数据库按链家族区分 `ERC20`/`TRC20`/`SPL`）及 `trongrid` 历史回填插件。
- **Phase 3（Solana Devnet 异构链适配器）已实现并通过 Devnet 实链验收**：
  - `internal/chains/solana/{client,finality,planner,scanner,decoder,helius}`：纯标准库 JSON-RPC 2.0 客户端（`getGenesisHash` 防混库校验、兼容 `confirmed`/`finalized`、安全跳过 `-32007`/`-32009` 跳块、支持 `maxSupportedTransactionVersion: 1` 兼容最新 v1 交易、`MinInterval` 限速与 `429` 退避）、`recentBlocks` 16 块缓存、提取顶层与 CPI 内部指令（`system` / `spl-token` / `spl-token-2022`）、严格过滤 `meta.err != nil` 失败交易、保留 Base58 大小写（`chain_token.token_type='SPL'`、`NATIVE -> SOL / 9`）及 `helius` 历史回填插件；前端已同步 Solscan 跳转与 Helius 回填切换。
- **待扩展模块（占位骨架）**：`internal/engine/finality`、`api/{handler,router}`。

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
│   │   └── solana/              # client / finality / planner / scanner / decoder / helius（已完成 Devnet 验收）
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

### 环境对照与启动命令（测试 vs 生产）

| 环境 | 配置文件 / 环境变量 | PostgreSQL 库 | 后端端口 / 前端入口 | 启动命令 |
| --- | --- | --- | --- | --- |
| **测试环境（Sepolia + Nile）** | `configs/test.yaml` + `.env`（参考 `.env.example`） | `multi_chain_indexer` | `:18080` / `http://localhost:5173/` | `./scripts/start-test.sh`（仅 API/回填加 `--mode=api`） |
| **生产环境（ETH + TRON 主网）** | `configs/production.yaml` + `.env.production`（参考 `.env.production.example`） | `multi_chain_indexer_prod`（独立库） | `:28080` / `http://localhost:4173/`（预览） | `./scripts/start-prod.sh --preview`（正式服务器去 `--preview` 并由 Nginx 反代） |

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
| `GET /api/v1/transfers?network=&task_key=&token=&address=&limit=&cursor_block=&cursor_id=` | Keyset 分页；`task_key` 筛选该任务的全部命中流水。`taskKey` 为首次写入任务，`taskKeys` 为已记录的全部命中任务。006 迁移仅能从旧数据恢复首次来源，重扫可补齐其他命中。 |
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
- **`start_block: 0`（默认）**：该链当前挂载的任务均无游标时，从**最新安全块**开始采集（EVM 为确认缓冲/finalized 头，TRON 为 solidified 固化块）。
- **`start_block: > 0`**：首次无游标时从指定高度开始（同一条链开启多个任务时，取所有启用任务中**最小的非零 `start_block`**）。
- **已有游标后重启**：只在该链**当前挂载任务的已有游标**中取最低 `last_scanned_height`，从下一块续扫。停用或移除的任务不会拖住其他任务；重新挂载落后的任务时，它的游标会重新参与选择。
- **想补老区间怎么办**：不要动主游标，直接使用管理后台「补历史 (RPC / Alchemy)」回填（会自动去重合并）；测试库若确实想彻底重扫，需先清空对应链在 `indexer_cursor` 中的记录后再重启。

### 补历史自动去重说明

两种回填模式在 `SaveBackfillBatch` 入库前**都会自动与实时扫描已入库的数据合并去重**（不重复存储同一笔转账，同时保留 `task_key` 用于来源追溯）：
- **EVM 日志**：ERC-20/721 使用区块内的 `logIndex`，而不是金额和地址。Alchemy 未提供明确的日志位置时，按交易回执匹配，无法唯一定位则整页报错。实时和回填无论何者先写，都按 `(chain_network_id, transaction_id, event_index)` 去重。
- **EVM 原生转账**：外层转账使用 `tx`，内部转账保留独立的 `alc:<uniqueId>`。历史不透明 ID 不会屏蔽规范日志；既有此类记录需核对回执后再清理，不会自动合并。

---

## 节点选型、免费额度实测与采集模式指南

### 1. 三条链免费节点的真实边界

| 链 | 出块速度 | 测试网（免费） | 主网全网实时扫（免费 Key） | 主网免费 Key 最适合的用法 |
| --- | --- | --- | --- | --- |
| **ETH** | ~12s / 块 | ✅ Sepolia 顺畅 | ✅ **Alchemy 免费档基本能扛**（`ERC-20 + ERC-721`，`batch_size: 10`） | 稳态全量扫代币 + 按地址回填（建议关闭全量原生 ETH 以省流量） |
| **TRON** | ~3s / 块 | ✅ Nile 顺畅（`TRX + TRC-20`） | ⚠️ 仅原生 `TRX` 可用；全量 `TRC-20` 易触发 `suspended for 30 s`（单块 400+ 笔回执） | 主网扫 `TRX`，或按地址回填 `TRC-20`；全量扫 `TRC-20` 需付费节点 |
| **Solana** | ~0.4s / Slot | ✅ Devnet 顺畅 | ❌ 公共节点极严，扛不住全网扫（每 Slot 1,000~3,000 笔交易） | Devnet 全量验收 + 主网按地址 / 按 Mint 定向拉取（Alchemy / Helius） |

> **实测消耗参考（Alchemy Free 30M CUs/月）**：
> - 采集 **191 个 ETH 主网 finalized 区块 / 65,785 笔 ERC-20 & NFT 转账 + 自动补全 420+ 个代币元信息**，仅消耗约 **43K CUs**（峰值 `64.7 / 500 CU/s`）。
> - 冷启动期约 1.5M CUs/天，常见代币缓存后稳态功耗更低，免费档可支撑较长时间常驻。
> - 生产环境建议 `ETH_MAINNET_RPC_URL` 与 `ALCHEMY_MAINNET_RPC_URL` 搭配商业节点；本地省额度混搭时，公共节点（`ethereum-rpc.publicnode.com`）仅允许单块 `eth_getLogs`，遇 `-32701` / `4444` 会自动故障切换至 Alchemy。

### 2. 地址规模怎么选采集模式？（记住这一条就省大钱）

> **地址少（< 50）按地址查；地址多（> 500 ～ 10,000+）扫区块 + 内存 `O(1)` 过滤，地址越多越划算！**

| 业务监听地址数量 | 推荐模式 | 原因说明 |
| --- | --- | --- |
| **1 ～ 50 个** | **逐地址精准查询 / 回填** | `alchemy_getAssetTransfers` / TronGrid `/v1/accounts/{addr}/transactions/trc20` / Solana `getSignaturesForAddress`，跳过 99%+ 无关交易，**免费 Key 即可支撑三条主网** |
| **500 ～ 10,000+ 个** | **全网扫块 + 内存 `AddressScope` O(1) 过滤** | 若对 10,000 个地址每分钟轮询一遍，一天高达 **1,440 万次请求**（任何免费 Key 都会秒爆）；改为每块拉 1 次 + 内存 `map` 过滤（1 万地址不到 **1 MB** 内存，新增到 10 万地址 **RPC 成本不涨一分钱**） |
| **冷热混合（大库低成本）** | **活跃地址高频 + 休眠地址低频对账** | 仅把“当前有待充币订单/近期活跃”的几十～几百个地址纳入高频轮询，其余休眠地址低频兜底对账 |

> **主网生产升级提示**：当需要 7×24 全量实时采集 **TRON 主网 TRC-20** 或 **Solana 主网全量 Slot** 时，请升级商业托管节点（TronGrid Pro / QuickNode / GetBlock / Chainstack / Helius）或自建全节点，并务必**主网与测试网使用独立 API Key、独立数据库**。

---

## 设计文档

- [多链架构总体设计蓝图](docs/MULTI_CHAIN_BLUEPRINT.md)
