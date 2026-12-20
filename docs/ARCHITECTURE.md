# eth-event-indexer 架构与业务数据流文档

这份文档用于快速建立和恢复对项目整体结构、追块流程、Reorg 回滚以及数据库设计的理解。所有图表均与**当前仓库代码**严格一致，后续随功能演进同步更新。

---

## 一、一句话定位与目录导图

**定位**：后台按区块顺序持续拉取 EVM 链上标准 ERC-20 `Transfer` 事件并幂等写入数据库，同时通过标准库 HTTP API 对外提供查询与同步状态监控。

| 路径 | 核心职责 |
|---|---|
| `cmd/indexer/main.go` | 程序入口：加载配置、连接 RPC/数据库、装配组件、启动 API 与索引循环、优雅退出 |
| `internal/config/config.go` | 环境变量解析与默认值（不硬编码密钥） |
| `internal/domain/types.go` | 领域模型（`Block`、`TransferEvent`、`SyncCursor`）与接口契约（`ChainClient`、`Store`） |
| `internal/chain/ethclient.go` | 封装 `go-ethereum`，拉取区块头与 `FilterLogs`，解码 ERC-20 `Transfer` 日志 |
| `internal/indexer/indexer.go` | 同步引擎：确认数缓冲、`parentHash` 连续性校验、Reorg 回溯与回滚重扫 |
| `internal/store/postgres.go` | PostgreSQL 存储实现（单事务原子写、`ON CONFLICT DO NOTHING`、级联删除回滚） |
| `internal/store/memory.go` | 与 `PostgresStore` 同语义的内存存储实现（供单元测试与无库试跑） |
| `internal/store/migrations/001_init.sql` | 数据库初始化表结构与索引定义 |
| `internal/api/server.go` | 纯标准库 `net/http` REST API 服务 |

---

## 二、图 1：系统架构与组件协作图

```mermaid
flowchart LR
    RPC["EVM JSON-RPC (Sepolia / Mainnet)"]
    Main["cmd/indexer/main.go (装配与生命周期)"]
    Chain["internal/chain (EthClient + ABI 解码)"]
    Indexer["internal/indexer (Run / SyncOnce)"]
    Store["internal/store (PostgresStore / MemoryStore)"]
    DB[("PostgreSQL (blocks / erc20_transfers / sync_cursors)")]
    API["internal/api (net/http Server)"]
    Client["调用方 / 前端 / curl"]

    Main --> Chain
    Main --> Store
    Main --> Indexer
    Main --> API

    Indexer -->|"BlockByNumber / FetchTransfers"| Chain
    Chain -->|"HeaderByNumber / FilterLogs"| RPC
    Indexer -->|"SaveBatch / RollbackFrom / GetCursor"| Store
    Store -->|"pgxpool 事务 SQL"| DB

    Client -->|"GET /healthz /status /transfers"| API
    API -->|"ListTransfers / GetCursor / Stats"| Store
    API -->|"LatestBlockNumber (可选)"| Chain
```

**关键解耦点**：`indexer` 与 `api` 不直接依赖 `go-ethereum` 或 `pgx`，而是只依赖 `domain.ChainClient` 和 `domain.Store` 两个接口。因此单测时可以用 `fakeChain` + `MemoryStore` 在不连网、不开库的情况下完整跑通同步与 Reorg 逻辑。

---

## 三、图 2：单次追块核心业务流程图（`SyncOnce`）

对应代码：[internal/indexer/indexer.go](../internal/indexer/indexer.go)

```mermaid
flowchart TD
    Start(["开始 SyncOnce"]) --> Latest["查询链上最新高度 latest"]
    Latest --> CheckConf{"latest < Confirmations ?"}
    CheckConf -- "是" --> Noop1(["返回 0, nil (等待出块)"])
    CheckConf -- "否" --> SafeHead["计算安全头 safeHead = latest - Confirmations"]

    SafeHead --> GetCur["读取本地游标 cursor = GetCursor"]
    GetCur --> HasCur{"cursor 是否存在 ?"}

    HasCur -- "不存在 (首次启动)" --> FirstFrom["fromBlock = StartBlock > 0 ? StartBlock : safeHead"]
    HasCur -- "存在 (续扫)" --> CheckReorg["checkAndRollbackReorg: 比对 cursor.LastBlock 哈希"]
    CheckReorg --> ReReadCur["重新读取游标 cursor"]
    ReReadCur --> AfterReorg{"cursor 仍存在 ?"}
    AfterReorg -- "是" --> ResumeFrom["fromBlock = cursor.LastBlock + 1"]
    AfterReorg -- "否 (已全部回滚)" --> FallbackFrom["fromBlock = StartBlock"]

    FirstFrom --> CheckGap{"fromBlock > safeHead ?"}
    ResumeFrom --> CheckGap
    FallbackFrom --> CheckGap

    CheckGap -- "是 (已追平)" --> Noop2(["返回 0, nil"])
    CheckGap -- "否" --> BatchRange["toBlock = min(fromBlock + BatchSize - 1, safeHead)"]

    BatchRange --> FetchHeaders["逐块拉取 [fromBlock..toBlock] 区块头"]
    FetchHeaders --> VerifyParent{"parentHash 连续性校验"}
    VerifyParent -- "批次内相邻块断裂" --> ErrMid(["返回错误，下轮重试"])
    VerifyParent -- "首块与 cursor.LastHash 不一致" --> RollbackTip["RollbackFrom(cursor.LastBlock) 并返回 0, nil"]
    VerifyParent -- "全部连续" --> FetchLogs["FetchTransfers(fromBlock, toBlock, Contracts)"]

    FetchLogs --> Decode["过滤 Removed 与 ERC-721，仅保留标准 ERC-20 Transfer"]
    Decode --> SaveTx["SaveBatch (单事务): 写入 blocks + erc20_transfers + sync_cursors"]
    SaveTx --> Done(["返回本批新提交区块数"])
```

**外部循环节奏（`Run`）**：
- 本轮同步到了新区块（`synced > 0` 且无错误）：仅停 `10ms` 立刻拉下一批，快速追赶历史。
- 已追平或发生错误：等待 `POLL_INTERVAL`（默认 `5s`）再进行下一轮。

---

## 四、图 3：Reorg 分叉重组与级联回滚流程

### 4.1 分叉场景示意图（对应 `TestIndexerBackfillConfirmationsAndReorg`）

```mermaid
flowchart LR
    B1["Block 1 (0xa1)"] --> B2["Block 2 (0xa2) - Transfer 0xt2"]
    B2 --> B3["Block 3 (0xa3) [共同祖先]"]

    B3 -. "作废分支 A (待回滚)" .-> A4["Block 4 (0xa4) - Transfer 0xt4"]
    A4 -.-> A5["Block 5 (0xa5) - Transfer 0xt5"]

    B3 ==> "规范新分支 B (重扫)" ==> N4["Block 4 (0xb4) - Transfer 0xt4b"]
    N4 ==> N5["Block 5 (0xb5)"]
    N5 ==> N6["Block 6 (0xb6)"]
```

### 4.2 回滚与重扫时序图

```mermaid
sequenceDiagram
    participant I as Indexer
    participant C as ChainClient
    participant S as Store (Single Tx)

    Note over I,S: 本地游标停在 Block 5 (0xa5)
    I->>S: GetBlock(5) -> 0xa5
    I->>C: BlockByNumber(5) -> 0xb5
    Note over I: 哈希不一致，触发 Reorg 回溯

    I->>S: GetBlock(4) -> 0xa4
    I->>C: BlockByNumber(4) -> 0xb4
    Note over I: 仍不一致，forkBlock 退到 4

    I->>S: GetBlock(3) -> 0xa3
    I->>C: BlockByNumber(3) -> 0xa3
    Note over I: 找到共同祖先 Block 3，停止回溯

    I->>S: RollbackFrom(4)
    Note over S: DELETE FROM blocks WHERE number >= 4；ON DELETE CASCADE 自动删除 0xt4 / 0xt5；游标回退至 Block 3 (0xa3)，reorg_events + 1

    I->>C: 拉取分支 B 的 Block 4..6 与 Transfer 日志
    I->>S: SaveBatch([4,5,6], [0xt4b])
    Note over S: 单事务写入新分支并推进游标到 Block 6 (0xb6)
```

---

## 五、图 4：数据库 ER 图与业务数据流

对应代码：[internal/store/migrations/001_init.sql](../internal/store/migrations/001_init.sql)

```mermaid
erDiagram
    blocks {
        BIGINT number PK "区块高度"
        TEXT hash UK "区块哈希 (小写 hex)"
        TEXT parent_hash "父区块哈希 (Reorg 校验)"
        BIGINT timestamp "区块时间戳"
        TIMESTAMPTZ created_at "写入时间"
    }

    erc20_transfers {
        BIGINT block_number PK,FK "所属区块高度 (ON DELETE CASCADE)"
        INTEGER log_index PK "区块内日志序号 (与 block_number 组成联合主键)"
        TEXT block_hash "所属区块哈希"
        TEXT tx_hash "交易哈希"
        INTEGER tx_index "交易在区块内序号"
        TEXT token "ERC-20 合约地址 (小写)"
        TEXT from_addr "转出地址 (小写)"
        TEXT to_addr "转入地址 (小写)"
        NUMERIC_78_0 amount_raw "原始转账金额 (uint256 精确存储)"
        TIMESTAMPTZ created_at "写入时间"
    }

    sync_cursors {
        TEXT name PK "索引任务游标名"
        BIGINT last_block "最新已提交区块高度"
        TEXT last_hash "最新已提交区块哈希"
        BIGINT reorg_events "累计触发回滚次数"
        TIMESTAMPTZ updated_at "更新时间"
    }

    blocks ||--o{ erc20_transfers : "ON DELETE CASCADE"
```

**已建立的查询索引**：
- `idx_transfers_from (from_addr, block_number DESC)`：按转出地址查最新转账。
- `idx_transfers_to (to_addr, block_number DESC)`：按转入地址查最新转账。
- `idx_transfers_token (token, block_number DESC)`：按代币合约查最新转账。
- `idx_transfers_tx_hash (tx_hash)`：按交易哈希反查。

---

## 六、图 5：REST API 查询数据流

对应代码：[internal/api/server.go](../internal/api/server.go)

```mermaid
sequenceDiagram
    participant U as Client
    participant A as HTTP Server
    participant S as Store
    participant C as ChainClient

    U->>A: GET /healthz
    A-->>U: 200 {"status":"ok"}

    U->>A: GET /status
    A->>S: GetCursor + Stats
    A->>C: LatestBlockNumber (可选，失败不阻断)
    A-->>U: 200 {cursor, blocks, transfers, chainHead, lag}

    U->>A: GET /transfers?token=&address=&limit=&offset=
    A->>S: ListTransfers(filter)
    A-->>U: 200 {items, count}

    U->>A: GET /address/{address}/transfers?token=&limit=&offset=
    alt 地址格式非法
        A-->>U: 400 {"error":"invalid ethereum address"}
    else 地址合法
        A->>S: ListTransfers(filter)
        A-->>U: 200 {address, items, count}
    end
```

---

## 七、关键设计决策（为什么这么写）

| 决策 | 选择 | 原因 |
|---|---|---|
| 金额字段类型 | PostgreSQL `NUMERIC(78, 0)` + Go `*big.Int` | EVM `uint256` 最大值有 78 位十进制数；`int64` 会溢出，`float` 会丢精度 |
| 转账表主键 | `(block_number, log_index)` + `ON CONFLICT DO NOTHING` | 同一规范区块内的日志序号全局唯一，重扫同一批区间天然幂等防重 |
| Reorg 清理策略 | `blocks` → `erc20_transfers` 外键 `ON DELETE CASCADE` | 回滚时只需在一个事务内 `DELETE FROM blocks WHERE number >= forkBlock`，不会残留孤儿事件 |
| 地址统一格式 | 入库与查询统一 `strings.ToLower` | 避免 EIP-55 大小写校验和地址与全小写地址导致查询漏匹配 |
| ERC-20 vs ERC-721 区分 | 校验 `len(l.Topics) == 3 && len(l.Data) >= 32` | 两者事件签名哈希相同，但 ERC-721 的 `tokenId` 也是 `indexed`，共有 4 个 topic |
| 安全头计算 | `latest - CONFIRMATIONS`（默认 `6`） | 避开刚出块最容易分叉的链尾，减少频繁回滚 |
| 端口隔离 | Docker 宿主机 `15432` / `18080` | 避开本机其他项目常用的 `5432` / `8080` |
| HTTP 框架 | 纯标准库 `net/http`（Go 1.22+ 路由模式） | 接口简单清晰，无需引入额外 Web 框架依赖 |

---

## 八、隔很久回来时的 3 分钟回忆顺序

1. 先扫一遍本文件的 **图 2（`SyncOnce`）** 和 **图 3（Reorg）**。
2. 打开 [001_init.sql](../internal/store/migrations/001_init.sql) 看 3 张表。
3. 打开 [indexer.go](../internal/indexer/indexer.go) 结合 [indexer_test.go](../internal/indexer/indexer_test.go) 看完整同步与回滚流程。
4. 想看后续分阶段演进计划，查看本地的 `docs/ROADMAP.md`（不随仓库提交）。
