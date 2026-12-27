# Multi-Chain Indexer Platform 总体蓝图与实施总纲

> 文档版本：v2.1（正式定稿版）
> 更新日期：2026-12-21
> 文档定位：**项目的唯一总蓝图（Single Source of Truth）**。回答一个核心问题——**我们最终要把这个项目做成什么样，以及怎么从今天的单链基础版一步步稳妥演进过去。**

---

## 一、这份文档整合了什么

本蓝图把现有三份材料融合成一套自洽、无冲突、可执行的完整方案：

1. **V1 基础版与工程加固项**：`multi-chain-indexer`（Sepolia ERC-20 单链闭环），补齐测试覆盖、错误脱敏、`chain_id` 强校验、`MAX_REORG_DEPTH`、批量拉头、退避重试、二分拆批、Keyset 游标分页、`/metrics`、Postgres 集成测试、Advisory Lock。
2. **多链平台规划（v1.1 → v2.1）**：多链架构、双维度环境模型、公共表 + 链扩展表、M0～M6 里程碑与 E1～E8 扩展路线（已去掉不必要的 `raw_data` 默认落盘和外部迁移工具）。
3. **核心架构设计图（5 项核心原则）**：
   - `Raw Data` 共享原始数据层 + 4 类索引任务（全量 / 合约 / 地址 / 自定义）+ 独立任务结果与独立游标；
   - **`Index Task → Scope Registry → Scope 实现 → Query Planner`** 过滤与查询优化架构；
   - **配置只做声明，Go 代码负责判断逻辑**（`Scope.Match`）；
   - **AI 导师式 6 步开发法**。

---

## 二、我们最终要做成什么样？

### 2.1 一句话终局定位

**一个用 Go 构建的、可配置切换测试/生产环境的、模块化可扩展的多链数据索引平台。**

它能持续从 **EVM（Ethereum、BSC、Polygon、Base 等）、TRON、Solana**（未来可扩展 Bitcoin）采集链上原始数据，按**任务 + Scope 范围 + Decoder 解析器**灵活产出标准化数据，通过统一 REST API、地址监听和 Webhook 对外提供可靠查询与通知服务。

### 2.2 最终平台能做什么（能力全景）

| 能力域 | 终局形态 |
|---|---|
| **多链采集** | 同一套引擎支持多条 EVM 网络（配置新增）、TRON（Nile / Mainnet）、Solana（Devnet / Mainnet），未来可扩展 Bitcoin |
| **共享一次采集与内存扇出** | 每个区块仅向 RPC 拉取 1 次，`RawBlock` / `RawEvent` 在内存中同时扇出给所有启用任务；**默认不落盘冗余 `raw_data` 防止爆盘**（未来复杂协议确需重放时再按需加回） |
| **灵活任务与范围（Scope）** | 同一条链可并行跑多个任务：**全量（Full）、合约（Contract）、地址（Address）、自定义组合（Composite/Custom）**，各任务结果与游标完全隔离 |
| **多协议解析（Decoder）** | 采集与解析彻底解耦：首期 `Native Transfer` + `ERC-20`（再扩展 `TRC-20`、`SPL Token`），后续按需加 `ERC-721`、`ERC-1155`、`DEX Swap`、自定义 ABI |
| **数据可靠性** | 单事务原子写 + 幂等去重 + 独立游标断点续扫 + `chain_id`/创世哈希强校验 + `MAX_REORG_DEPTH` 回滚保护 + 分链 Finality 策略 |
| **环境与部署** | `Build Once, Deploy Anywhere`：同一份 Docker 镜像靠配置与环境变量区分 `test` / `production`，数据库、RPC 凭据、游标完全隔离 |
| **对外服务与业务** | 统一 REST API（错误脱敏、参数校验、Keyset 游标分页、鉴权限流）+ 地址监听 + Webhook 签名投递与重试 |
| **生产可观测性** | JSON 结构化日志、请求日志中间件、Prometheus `/metrics`、真实 PostgreSQL 集成测试接入 CI、多实例 Advisory Lock 防双写 |

### 2.3 明确不做什么（控制复杂度，避免烂尾）

- **不做动态插件市场**：首期采用 Go 接口 + 编译期静态注册（Registry），不用 Go `plugin` 动态加载。
- **不强行把异构链塞进一张宽表**：不把 Solana 的 `Slot/Instruction` 或 Bitcoin 的 `UTXO` 硬掰成 EVM 的 `Receipt/Logs`。
- **不存用户钱包私钥**：索引平台是只读链上数据的基础设施，不承担签名发交易职责。
- **不过早拆成一堆微服务**：逻辑边界先按模块拆清楚，初期保持模块化单体或 `indexer` / `api` 两个进程，规模起来再拆 Worker。
- **不一次性把所有链写完**：严格先做完一条 EVM 测试网的“生产级垂直闭环”，再横向扩链和协议。

---

## 三、八条核心架构原则

1. **统一业务模型，保留链原生扩展**：公共表服务跨链查询；链专属扩展表保留原生语义与精度。**默认不将全量原始 JSON 落盘进 PostgreSQL**（采集仅在内存中共享扇出），未来确需复杂协议重放时再按需归档。
2. **环境与网络是两个独立维度**：`environment`（`test` / `production`）和 `chain_network`（`ethereum-sepolia` / `ethereum-mainnet` / `tron-nile` / `solana-devnet` 等）绝不混为一谈。
3. **同一份代码构建一次，多环境部署**：不为测试和生产维护两套代码分支；镜像用不可变版本标签（Git SHA / Release），不用浮动 `latest`。
4. **测试与生产严格隔离**：独立数据库（生产用独立实例）、独立 RPC 凭据、独立游标；禁止生产配置静默回退到测试库，也禁止复制测试游标初始化生产。
5. **配置只负责声明，Go 代码负责判断**：YAML / 数据库任务表只声明“用哪个 Scope、什么 Decoder、哪些参数、从哪开始”；`AND/OR` 组合与复杂过滤逻辑全部写在 Go 代码中并可单测。
6. **新增链、新增网络、新增交易类型、新增业务四者解耦**：各走各的扩展路径，互不修改彼此核心代码。
7. **采集与解码分离、游标由引擎统一提交**：Decoder 和 Scope 不直接操作数据库、不直接推进游标；只有整批数据事务提交成功后，游标才能前进。
8. **先打通垂直闭环，再横向扩展；AI 导师式推进**：不一次性生成大而全的空壳，每一步都讲清原理、跑通验证、理解吃透后再进下一步。

---

## 四、终局总体架构图

```mermaid
flowchart TD
    subgraph External["外部服务与用户"]
        Client["前端 / 业务系统 / 运维"]
        WebhookTarget["Webhook 接收端"]
        Prom["Prometheus / Grafana"]
    end

    subgraph Serving["对外服务层 (cmd/api)"]
        API["REST API (参数校验 / 错误脱敏 / 游标分页 / 限流鉴权)"]
        Health["/health /ready /metrics"]
    end

    subgraph App["应用与业务层 (internal/app / webhook)"]
        UseCase["Application Services (查询 / 任务管理 / 监听)"]
        Handlers["Business Handlers (地址监听 / 支付确认 / Webhook 投递)"]
    end

    subgraph Engine["索引调度引擎层 (cmd/indexer / internal/indexer)"]
        Scheduler["索引任务调度器 (Full / Contract / Address / Custom)"]
        ScopeReg["Scope Registry (Contract / Address / Composite / Full)"]
        Planner["Query Planner (生成链原生查询计划)"]
        DecReg["Decoder Registry (Native / ERC-20 / NFT / DEX / Custom)"]
        Finality["Finality / Reorg 策略 (确认数 / finalized / 回滚深度保护)"]
        Lock["Advisory Lock + ChainID 强校验"]
    end

    subgraph Adapters["多链适配层 (internal/chains)"]
        EVM["EVM Adapter + Scanner (批量拉头 / 退避重试 / 二分拆批)"]
        TRON["TRON Adapter + Scanner (Blocks / Events)"]
        SOL["Solana Adapter + Scanner (Slots / Tx / Instructions)"]
    end

    subgraph Networks["区块链网络 (Test / Production)"]
        NetEVM["Ethereum / BSC / Polygon / Base"]
        NetTRON["TRON (Nile / Mainnet)"]
        NetSOL["Solana (Devnet / Mainnet)"]
    end

    subgraph Storage["存储层 (internal/store / PostgreSQL)"]
        Core[("公共核心表 (blocks / tx / token / transfer)")]
        Ext[("链专属扩展表 (evm_* / tron_* / solana_*)")]
        Meta[("任务与元信息 (chain_network / task / cursor / watched_address / webhook)")]
        DLQ[("异常登记表 failed_events (可选死信队列)")]
    end

    Client --> API
    Prom --> Health
    API --> UseCase
    UseCase --> Core
    UseCase --> Ext
    UseCase --> Meta
    Handlers --> WebhookTarget

    Lock --> Scheduler
    Scheduler --> ScopeReg
    ScopeReg --> Planner
    Planner --> Adapters

    EVM --> NetEVM
    TRON --> NetTRON
    SOL --> NetSOL

    Adapters -->|"内存共享扇出"| ScopeReg
    ScopeReg --> DecReg
    DecReg --> Core
    DecReg --> Ext
    Finality --> Core
    Finality --> Meta
    Scheduler --> Meta
    Scheduler -.->|"单条毒丸异常(可选)"| DLQ
    Core --> Handlers
```

### 4.2 总体端到端业务流程图（全链路完整版）

这张图把**所有环节、所有链、采集端与查询端条件查询、解释器（Decoder）、防限流、Reorg 回滚、失败兜底、历史回填、存储、监控和通知**全部串在一张图里：

```mermaid
flowchart TD
    %% === 1. 启动与校验阶段 ===
    subgraph Boot["1. 启动与配置强校验 (Fail-Fast)"]
        Cfg["加载 configs/config.yaml + test/production.yaml + 环境变量 Secret"]
        CheckCfg{"必填项与环境隔离校验?"}
        CfgErr(["直接退出 (拒绝启动)"])
        ChainIDChk{"RPC 网络身份 == 预期 & 库内记录?"}
        Lock["获取 PostgreSQL Advisory Lock (防多实例双写)"]

        Cfg --> CheckCfg
        CheckCfg -- "失败" --> CfgErr
        CheckCfg -- "通过" --> ChainIDChk
        ChainIDChk -- "不一致 (防混库)" --> CfgErr
        ChainIDChk -- "一致" --> Lock
    end

    %% === 2. 采集前条件合并 ===
    subgraph Plan["2. 任务声明与采集条件合并 (每条链 1 份计划)"]
        Tasks["读取该链已启用的 Index Tasks (YAML / DB)"]
        ScopeReg["Scope Registry (Full / Contract / Address / Composite)"]
        QP["QueryPlanner (翻译为链原生过滤提示)"]
        Merger["QueryPlan Merger (合约与 Topic 取并集，如 ERC-20 与 ERC-721 共用 Transfer Topic)"]

        Tasks --> ScopeReg --> QP --> Merger
    end

    Lock --> Tasks

    %% === 3. 多链一次采集 (防限流) ===
    subgraph Ingest["3. 单链统一采集器 Chain Ingestor (每个高度只拉 1 次 RPC)"]
        SafeHead["计算安全头 (EVM: confirmations / finalized; Solana: confirmed / finalized)"]
        ReorgChk{"哈希 / parentHash 连续性校验?"}
        ReorgDepth{"回滚深度 <= MAX_REORG_DEPTH?"}
        StopAlert(["停机告警 ErrReorgTooDeep (拒绝自动删库)"])
        Rollback["单事务回滚作废分支 (ON DELETE CASCADE) 并从共同祖先重扫"]

        RPCPool["RPC 节点池 (令牌桶限流 + 主备切换 + 指数退避 + 批量拉头 + FilterLogs 二分拆批)"]
        NetEVM["EVM 网络 (Ethereum / BSC / Polygon / Base)"]
        NetTRON["TRON 网络 (Nile / Mainnet)"]
        NetSOL["Solana 网络 (Devnet / Mainnet)"]

        SafeHead --> ReorgChk
        ReorgChk -- "发现分叉" --> ReorgDepth
        ReorgDepth -- "超上限" --> StopAlert
        ReorgDepth -- "安全范围内" --> Rollback --> RPCPool
        ReorgChk -- "正常连续" --> RPCPool
        RPCPool --> NetEVM
        RPCPool --> NetTRON
        RPCPool --> NetSOL
    end

    Merger --> SafeHead

    %% === 4. 内存共享扇出 + 解释器 ===
    subgraph Decode["4. 内存共享扇出 + 解释器 (0 额外 RPC，不落盘冗余原稿)"]
        RawData["内存批次数据 (RawBlock / RawEvent，用完即 GC 释放)"]
        FanOut["内存扇出给该链所有启用任务 (ERC-20 / ERC-721 / 钱包监听 / 自定义)"]
        ScopeMatch{"Scope.Match(rawEvent) 精确二次判定 (AND/OR 逻辑)?"}
        Skip(["忽略 (仅当前任务跳过)"])

        DecReg["Decoder Registry (按链 + 名称 + 版本分发解释器)"]
        DecEVM["EVM 解释器: Native / ERC-20 (3 topics) / ERC-721 (4 topics) / ERC-1155 / DEX"]
        DecTRON["TRON 解释器: TRX / TRC-20 (保留 Base58/Hex)"]
        DecSOL["Solana 解释器: SOL / SPL Token (outer/inner instructions)"]
        Mapper["Mapper 映射器 (地址按链规范化 / 金额 uint256 大整数)"]

        RawData --> FanOut --> ScopeMatch
        ScopeMatch -- "不命中" --> Skip
        ScopeMatch -- "命中" --> DecReg
        DecReg --> DecEVM
        DecReg --> DecTRON
        DecReg --> DecSOL
        DecEVM & DecTRON & DecSOL --> Mapper
    end

    NetEVM & NetTRON & NetSOL --> RawData

    %% === 5. 单事务落库 & 失败兜底 ===
    subgraph Store["5. PostgreSQL 单事务原子落库 (幂等防重，宁卡勿跳)"]
        TxCommit["BEGIN -> ON CONFLICT 写入 chain_block / tx / token / transfer + 链专属扩展表 -> 更新各任务独立 indexer_cursor -> COMMIT"]
        RollbackTx["失败自动 ROLLBACK (游标不前进，下轮重试)"]
        Backfill["独立 Backfill / 历史 API 回填 (老地址或新合约补历史，不动主游标)"]
        DBBiz[("公共业务表 + evm_*/tron_*/solana_* 扩展表 + 独立游标")]
        DLQDB[("failed_events (可选毒丸异常表)")]

        TxCommit -- "任何错误" --> RollbackTx
        TxCommit -- "成功" --> DBBiz
        TxCommit -.->|"可选: 单条解码失败"| DLQDB
        Backfill -.->|"幂等补齐历史"| DBBiz
    end

    Mapper --> TxCommit

    %% === 6. 对外查询条件查询 + 通知 + 监控 ===
    subgraph Serve["6. 对外服务、条件查询、通知与监控"]
        Client["调用方 / 前端 / 运维"]
        API["REST API (/api/v1/transfers?network=&token=&address=&task=&fromHeight=&toHeight=&limit=&cursor=)"]
        Validate["参数校验 (地址/哈希/cursor) + 错误脱敏 + 请求日志 + 鉴权限流"]
        Keyset["Keyset 游标分页查询 (走组合索引，百万行毫秒级)"]
        Webhook["Webhook 投递器 (命中监听地址 -> HMAC 签名 -> 失败退避重试)"]
        Obs["可观测性 (JSON 日志 + /metrics Prometheus 延迟/错误/Reorg/耗时)"]

        Client --> API --> Validate --> Keyset --> DBBiz
        DBBiz --> Webhook
        TxCommit --> Obs
        RPCPool --> Obs
    end
```

---

## 五、核心机制详解：`Scope` + `QueryPlanner` + `Decoder`

这一部分整合了你今天保存的 3 张架构设计图，是整个平台以后**最不容易改乱**的灵魂设计。

### 5.1 一次采集 + 本地扇出流水线（绝不重复扫描 RPC）

```mermaid
flowchart LR
    Tasks["多个 Index Tasks (ERC-20 / ERC-721 / 钱包监听)"] --> Reg["Scope Registry"]
    Reg --> Scopes["多个 Scope 实例 (Contract / Address / Composite / Full)"]
    Scopes --> QP["Query Planner + PlanMerger (取地址/Topic 并集)"]
    QP --> Fetch["单链 Chain Ingestor (每个高度仅拉 1 次 RPC)"]
    Fetch --> SaveRaw["内存共享 RawBlock / RawEvent (不落盘，用完即释放)"]
    SaveRaw --> Match["本地扇出: 各任务 Scope.Match(ctx, rawEvent)"]
    Match -- "不命中" --> Skip["仅该任务忽略"]
    Match -- "命中" --> Decode["Decoder.Decode (按版本解析)"]
    Decode --> Map["Mapper (公共模型 + 链扩展模型)"]
    Map --> Tx["单事务: 写业务表 + 推进各任务独立游标"]
```

> **为什么要同时有 `QueryPlanner` 和 `Scope.Match`？**
> - `QueryPlanner` 负责**省流量**：把能下推给 RPC 节点的条件（如 EVM 的合约地址数组、Topic、区块范围）提前过滤，避免把全网无用日志都拉回来。
> - `Scope.Match` 负责**保准确**：对于 RPC 节点原生不支持的复杂条件（如“转入地址在名单内 **AND** 金额大于阈值 **OR** 来自某个合约”），在 Go 代码里做最终兜底校验，确保入库结果 100% 精准。

### 5.2 配置只声明，Go 写逻辑

**YAML / 任务表只负责声明**（示例）：

```yaml
tasks:
  # 任务 1：只监控指定合约的 ERC-20 转账
  - task_key: sepolia_erc20_usdc
    network: ethereum-sepolia
    decoder: erc20_transfer
    decoder_version: v1
    scope: contract_scope
    scope_params:
      contracts:
        - "0x1c7D4B196Cb0C7B01d743Fbc6116a902379C7238" # Sepolia USDC
    start_block: 7500000
    enabled: true

  # 任务 2：监控全部 ERC-721 NFT 转账（与任务 1 共用同一次 RPC 拉取！）
  - task_key: sepolia_erc721_all
    network: ethereum-sepolia
    decoder: erc721_transfer
    decoder_version: v1
    scope: full_scope
    scope_params: {}
    start_block: 7500000
    enabled: true

  # 任务 3：仅在需要“全量 ERC-20”时开启（通常与任务 1 二选一，或仅用于不同下游目的如大户告警）
  - task_key: sepolia_erc20_all
    network: ethereum-sepolia
    decoder: erc20_transfer
    decoder_version: v1
    scope: full_scope
    scope_params: {}
    start_block: 0
    enabled: false
```

**Go 接口负责具体判定与解析**（方向示意，不绑定任何链 SDK 类型）：

```go
// Scope 定义某个索引任务对原始链上事件的过滤判定契约。
// Scope defines the filtering contract for an indexing task against raw chain events.
type Scope interface {
	Name() string
	Match(ctx context.Context, event *RawEvent) (bool, error)
}

// QueryPlanner 将 Scope 翻译为具体链的原生 RPC 查询优化条件。
// QueryPlanner translates a Scope into chain-native RPC filter hints.
type QueryPlanner interface {
	BuildQuery(ctx context.Context, scope Scope, fromHeight, toHeight uint64) (QueryPlan, error)
}

// PlanMerger 将同一条链上所有启用任务的 QueryPlan 合并为一个最小请求集合（取并集），确保每个区块只拉 1 次 RPC。
// PlanMerger merges QueryPlans from all enabled tasks on the same network into a union plan so each block is fetched once.
type PlanMerger interface {
	ChainType() string
	Merge(plans []QueryPlan) (QueryPlan, error)
}

// Decoder 将命中范围的原始数据解析为平台统一的领域记录。
// Decoder parses matched raw data into platform-owned domain records.
type Decoder interface {
	Name() string
	Version() string
	ChainType() string
	SupportedTypes() []string
	Decode(ctx context.Context, input DecodeInput) ([]DecodedRecord, error)
}

// ChainAdapter 封装单条链家族的底层连接、身份识别与最新高度读取。
// ChainAdapter encapsulates connection, network identity, and head queries for a chain family.
type ChainAdapter interface {
	NetworkIdentity(ctx context.Context) (NetworkIdentity, error)
	LatestHeight(ctx context.Context) (uint64, error)
	Close() error
}

// FinalityPolicy 定义每条链独立的确认、最终性与分叉判定策略。
// FinalityPolicy defines chain-specific confirmation, finality, and reorg evaluation rules.
type FinalityPolicy interface {
	Evaluate(ctx context.Context, block RawBlock) (FinalityStatus, error)
}
```

### 5.3 职责归属速查表

| 内容 | 应该放在哪里 | 原因 |
|---|---|---|
| 任务启用哪条链、哪个 Decoder、哪个 Scope | YAML / 数据库任务配置 | 配置变更无需改核心逻辑 |
| 合约地址列表、监听地址、起始块高等参数 | Scope 初始化参数 | 参数化复用同一套 Go 实现 |
| `AND` / `OR` 组合判定逻辑 | Go `CompositeScope` | 类型安全、可写单元测试 |
| 复杂业务筛选规则 | Go 实现 | 避免发明难调试的配置文件脚本语言 |
| 链原生 RPC 过滤优化（如 `FilterLogs.Addresses`） | `QueryPlanner` | 屏蔽链差异，最大化省 RPC 额度 |
| 最终数据范围校验 | `Scope.Match` | 防止节点返回多余数据污染任务结果 |
| 解析器版本 | `Decoder.Version()` | 记录每条记录由哪个版本解释器产出，便于排障与对比回填 |

### 5.4 四种扩展路径（未来加新东西怎么改）

| 需求 | 怎么做 | 动不动已有核心代码？ |
|---|---|---|
| **加一条新的 EVM 网络**（如 BSC、Polygon、Base） | 新增网络配置 + Chain ID / Genesis 校验，复用 EVM Adapter & Scanner & Decoder | **不动** |
| **加一种新的非 EVM 链**（如 TRON、Solana、Bitcoin） | 新建 `internal/chains/<chain>/` 实现 Adapter、Scanner、FinalityPolicy 和专属扩展表 | **不动已有链** |
| **加一种新的交易/事件类型**（如 ERC-721、ERC-1155、Uniswap Swap） | 新增 Decoder 并静态注册到 Registry；启用新任务（独立游标） | **不动 Scanner 和已有 Decoder** |
| **加一种新的过滤范围或业务**（如大额告警、支付确认、Webhook） | 新增 Scope 实现或 Business Handler，在配置中挂接 | **不动 RPC 采集层** |

---

## 六、运行环境 × 链网络双维度配置模型

### 6.1 两个维度严格分开

| 维度 | 取值示例 | 决定什么 |
|---|---|---|
| **运行环境 `environment`** | `test` / `production` | 用哪个数据库、哪套凭据、日志级别、告警策略、部署规模 |
| **链网络 `chain_network`** | `ethereum-sepolia` / `ethereum-mainnet` / `tron-nile` / `tron-mainnet` / `solana-devnet` / `solana-mainnet` | 连哪个 RPC、预期 ChainID/Genesis、确认/最终性策略、数据所属网络 |

### 6.2 配置文件结构与加载优先级

```text
configs/
├── config.yaml       # 公共默认值（不含密钥、不含环境地址）
├── test.yaml         # 测试环境网络声明与变量占位符
└── production.yaml   # 生产环境网络声明与变量占位符
```

加载优先级（后者覆盖前者）：
1. `configs/config.yaml` 默认值
2. 环境专属 YAML（`test.yaml` 或 `production.yaml`）
3. 环境变量覆盖（如 `SEPOLIA_RPC_URL`、`PROD_DATABASE_DSN`）
4. 启动强校验：缺必填项、密钥为空、生产配置疑似指向测试库、`APP_ENV` 与 `--config` 冲突时直接 **Fail-Fast 退出**。

**端口与密钥安全约定**：
- 本地开发宿主机端口默认避开 `8080` / `5432`，统一使用 `18080`（HTTP API）和 `15432`（PostgreSQL）；容器内部端口可保持 `8080` / `5432`。
- YAML 里只写 `${VAR_NAME}` 占位符；真实凭据通过 `.env`（已忽略）或部署平台 Secret 注入。
- 启动日志只打印某 Secret「已配置 / 未配置」，绝不打印其值。

---

## 七、多链数据模型与 ER 图

### 7.1 核心设计准则

- **所有数据必带 `chain_network_id`**：彻底杜绝不同链哈希/高度冲突。
- **金额严禁浮点数**：统一存最小单位整数（PostgreSQL `NUMERIC(78, 0)` 或定长十进制整数字符串）+ Go `*big.Int`。
- **地址按链规则规范化**：EVM 可统一转小写；TRON（Base58/Hex）和 Solana（Base58 区分大小写）**绝不能粗暴转小写**。
- **Token 以 `(chain_network_id, contract_address/mint)` 唯一**：Symbol 不是唯一标识。
- **内存共享采集 + 独立任务游标**：同一区块只拉取一次，在内存中同时分发给多个任务；默认不落盘冗余 `raw_data`，各任务各自维护 `indexer_cursor`。

### 7.2 公共核心表 ER 图

```mermaid
erDiagram
    chain_network {
        BIGINT id PK
        TEXT chain_type "EVM / TRON / SOLANA"
        TEXT network UK "ethereum-sepolia 等"
        TEXT native_chain_id "EVM chain id 或原生标识"
        TEXT genesis_hash "可选创世哈希校验"
        BOOLEAN is_enabled
        TIMESTAMPTZ created_at
    }

    chain_block {
        BIGINT id PK
        BIGINT chain_network_id FK
        BIGINT block_number "EVM/TRON 高度; Solana 映射 Slot"
        TEXT block_hash
        TEXT parent_hash
        BIGINT block_time
        BOOLEAN is_canonical
        TEXT finality_status "pending / confirmed / finalized / orphaned"
        TIMESTAMPTZ created_at
    }

    chain_transaction {
        BIGINT id PK
        BIGINT chain_network_id FK
        BIGINT block_id FK
        TEXT tx_hash "Solana 映射 signature"
        INTEGER transaction_index
        TEXT from_address
        TEXT to_address
        TEXT native_value "最小单位十进制字符串"
        TEXT status
        TEXT tx_type
        TIMESTAMPTZ created_at
    }

    chain_token {
        BIGINT id PK
        BIGINT chain_network_id FK
        TEXT contract_address "Solana 对应 Mint 地址"
        TEXT symbol
        TEXT name
        INTEGER decimals
        TEXT token_type "NATIVE / ERC20 / ERC721 / ERC1155 / SPL"
        TIMESTAMPTZ created_at
    }

    chain_transfer {
        BIGINT id PK
        BIGINT chain_network_id FK
        BIGINT transaction_id FK
        BIGINT block_id FK
        BIGINT token_id FK
        TEXT task_key "产出该记录的任务标识"
        TEXT from_address
        TEXT to_address
        NUMERIC_78_0 amount "最小单位精确整数"
        TEXT transfer_type "NATIVE / TOKEN / NFT"
        TEXT event_index "链内稳定定位: LogIndex / Instruction路径"
        TEXT decoder_version
        TIMESTAMPTZ created_at
    }

    indexer_task {
        BIGINT id PK
        BIGINT chain_network_id FK
        TEXT task_key UK "任务唯一名"
        TEXT decoder_name
        TEXT decoder_version
        TEXT scope_name
        JSONB scope_params
        BIGINT start_height
        BOOLEAN is_enabled
        TIMESTAMPTZ updated_at
    }

    indexer_cursor {
        BIGINT id PK
        BIGINT chain_network_id FK
        TEXT indexer_type
        TEXT task_key "与任务一一对应"
        BIGINT last_scanned_height
        BIGINT last_finalized_height
        TEXT last_block_hash
        BIGINT reorg_events
        TIMESTAMPTZ updated_at
    }

    webhook_endpoint {
        BIGINT id PK
        BIGINT chain_network_id FK
        TEXT url
        TEXT secret_ref "密钥引用名，不存明文"
        BOOLEAN is_enabled
    }

    webhook_delivery {
        BIGINT id PK
        BIGINT endpoint_id FK
        BIGINT transfer_id FK
        TEXT status "pending / success / failed"
        INTEGER attempts
        TIMESTAMPTZ next_retry_at
    }

    chain_network ||--o{ chain_block : "owns"
    chain_network ||--o{ chain_token : "owns"
    chain_network ||--o{ indexer_task : "owns"
    chain_network ||--o{ indexer_cursor : "owns"
    chain_block ||--o{ chain_transaction : "contains"
    chain_block ||--o{ chain_transfer : "contains"
    chain_transaction ||--o{ chain_transfer : "emits"
    chain_token ||--o{ chain_transfer : "denominates"
    webhook_endpoint ||--o{ webhook_delivery : "tracks"
    chain_transfer ||--o{ webhook_delivery : "triggers"
```

### 7.3 链专属扩展表（按里程碑逐个添加，不一次建完）

| 链家族 | 扩展表 | 保留的原生字段 |
|---|---|---|
| **EVM** | `evm_transaction_ext` / `evm_receipt` / `evm_log` | `nonce`、`gas`、`gas_price`、`max_fee`、`input`、`status`、`gas_used`、`effective_gas_price`、`topics`、`data`、`log_index`、`removed` |
| **TRON** | `tron_transaction_ext` / `tron_contract_event` | `raw_data`、`expiration`、`fee_limit`、`resource_usage`、`result`、`event_name`、`topics`、`data`、`event_index` |
| **Solana** | `solana_transaction_ext` / `solana_instruction` / `solana_inner_instruction` | `slot`、`recent_blockhash`、`fee`、`err`、`compute_units`、`confirmation_status`、`program_id`、`accounts`、`parent_instruction_index`、`inner_index` |

### 7.4 分链 Reorg 与 Finality 差异

```mermaid
flowchart TD
    Check["校验新批次与本地状态"] --> Type{"链家族类型"}
    Type -- "EVM / TRON" --> EvmReorg["比对 Block Hash 与 ParentHash"]
    EvmReorg --> Fork{"是否发现分叉?"}
    Fork -- "是" --> Ancestor["回溯找共同祖先，计算回滚深度 depth"]
    Ancestor --> Guard{"depth > MAX_REORG_DEPTH?"}
    Guard -- "是" --> StopAlert["停机告警，拒绝自动删库"]
    Guard -- "否" --> Rollback["单事务回滚/标记 orphaned 并重扫新分支"]
    Fork -- "否" --> Commit["按 confirmations 或 finalized 推进安全头"]

    Type -- "Solana" --> SolCommit["按 commitment (confirmed / finalized) 推进 Slot"]
    SolCommit --> SolMiss["跳过 skipped slot，以 finalized 状态作为最终结算依据"]
```

---

## 八、目标目录结构 & 与当前仓库的平滑演进映射

我们**不需要推翻现有的 `multi-chain-indexer` V1 实现重写**！当前代码就是我们最扎实的起点（已经验证了游标、事务、幂等、Reorg、单测和 CI）。未来按以下映射平滑演进：

| 当前文件（已有） | 目标位置（终局多链） | 演进方式 |
|---|---|---|
| `cmd/indexer/main.go` | `cmd/indexer/main.go` + `cmd/api/main.go` | 先通过 `--mode=indexer\|api\|all` 分离，需要独立部署时再拆两个入口 |
| `internal/config/config.go` | `internal/config/` | 先补齐校验单测，后续增加 YAML 加载与 `environment × chain_network` 模型 |
| `internal/domain/types.go` | `internal/core/model/` + `internal/core/ports/` | 逐步抽象平台自有 `RawBlock`/`RawEvent`/`Scope`/`Decoder`/`ChainAdapter`/`FinalityPolicy` |
| `internal/chain/ethclient.go` | `internal/chains/evm/{client,scanner,decoder,mapper}/` | 先加批量拉头、退避重试、二分拆批，再按职责拆子包，并预留 `tron/`、`solana/` |
| `internal/indexer/indexer.go` | `internal/indexer/{engine,scheduler,checkpoint,finality}/` | 先加 `MAX_REORG_DEPTH` 与 `finalized` 开关，再升级支持多任务与 `Scope` 调度 |
| `internal/store/postgres.go`、`memory.go` | `internal/storage/postgres/` + 内存测试实现 | 先补 `chain_meta` 与 Keyset 分页，再演进到多链 Schema（继续使用 Go `//go:embed` 嵌入式 SQL 启动建表，不引入外部迁移工具） |
| `internal/api/server.go` | `internal/api/{handler,middleware,router}/` | 先做错误脱敏、参数校验、请求日志与游标分页，后续升级 `/api/v1/...` 与鉴权限流 |
| （待新增） | `internal/observability/{logging,metrics}/` | 增加 JSON 日志与 `/metrics` 指标 |
| （待新增） | `internal/webhook/` | 地址监听命中后的签名投递与重试 |
| `docker-compose.yml` | `deployments/{test,production}/compose.yaml` | 保持 Build Once, Deploy Anywhere，宿主机端口继续避开 `8080`/`5432` |

---

## 九、API 与可观测性规划

### 9.1 API 演进路径

- **当前已实现（保留兼容）**：`GET /healthz`、`GET /status`、`GET /transfers`、`GET /address/{address}/transfers`
- **近期增强**：参数严格校验、错误脱敏、请求日志、Keyset 游标分页（`cursor` / `nextCursor` / `hasMore`）、`GET /metrics`
- **多链平台终版（`/api/v1/...`，查询必须显式带 `chain`/`network`）**：
  - `GET /health`（存活）、`GET /ready`（依赖就绪：DB + 关键配置）
  - `GET /api/v1/chains`
  - `GET /api/v1/blocks/{height}`
  - `GET /api/v1/transactions/{hash}`
  - `GET /api/v1/transfers`
  - `GET /api/v1/tokens`
  - `POST /api/v1/addresses/watch`
  - `POST /api/v1/webhooks`

### 9.2 核心监控指标与日志字段

- **Metrics**：`indexer_latest_height`、`indexer_scanned_height`、`indexer_lag`、`indexer_batches_total`、`indexer_blocks_total`、`indexer_transfers_total`、`indexer_reorgs_total`、`indexer_errors_total`、`rpc_request_duration_seconds`、`rpc_requests_total`、`db_write_duration_seconds`、`webhook_delivery_total`。
- **结构化日志必填字段**：`environment`、`chain_network`、`indexer_type`/`task_key`、`height`/`slot`、`tx_hash`（适用时）、`request_id`、`error_type`。**严禁记录任何 Secret。**

---

## 十、总实施路线图（融合昨日 12 步加固 + 今日多链里程碑）

> 每一阶段都保证项目**随时可编译、可测试、可运行**。不要跳级一次性堆代码。

| 阶段 | 核心目标 | 完成标志（Acceptance） |
|---|---|---|
| **Stage 1：当前 EVM 单链稳固（原 Phase 1）** | ✅ 已完成（纯 V2 模块化重构，V1 代码已清除）；各子包单测覆盖 65%–100%，API 错误脱敏 | `go test -race` 全绿；接口不泄露内部错误 |
| **Stage 2：链安全护栏与 RPC 抗压（原 Phase 2 + 3）** | ✅ 已完成：`chain_id` 防混库强校验、`MAX_REORG_DEPTH` 熔断、`use_finalized_head`、`BatchCallContext` 批量拉头、退避重试 + `FilterLogs` 二分拆批、Keyset 游标分页、JSON 日志 + `/metrics`、HTTP 请求日志中间件、真实 PG 集成测试与 CI Service | `go test -race` + PG 集成 + CI 全绿 |
| **Stage 3：多链骨架重构（对应 M0 + M1）** | ✅ 已完成：`configs/{config,test,production}.yaml` 与 Fail-Fast 校验、`core/{model,ports,errors}` 零 SDK 依赖、静态 `Chain`/`Scope`/`Decoder` 注册表、嵌入式 `migrations/001_init_core.sql`（7 张核心表，纯中文表/字段注释） | 已通过 Docker + 真实 Sepolia 验收 |
| **Stage 4：EVM 升级为多任务平台闭环（对应 M2 + M3 升级版）** | ✅ **EVM / ETH 闭环全部验收通过**：Sepolia `erc20_transfer@v1` + `erc721_transfer@v1` 双任务实测（37 块 / 9,795 ERC-20 + 51 ERC-721）、原生 ETH 按需扫描（Sepolia 实时块 `12409413` 命中 9 笔）、ERC-20 元信息自动补全（Sepolia PG 已回填 `NATIVE=ETH/18` + 10 个真实代币）、后台 Worker（`tokenmeta` + `AddressReloader` + `webhook` + `backfill`）已接入 `cmd/indexer/` 优雅停机、**Ethereum Mainnet（`chain_id=1`）只读短窗口验收通过** | 同一网络多任务共用 1 次采集、游标独立，Sepolia 与 Mainnet 均通过实链验收 |
| **Stage 5：TRON 适配（对应 M4）** | ✅ **Nile 适配器实现并通过实链只读验收**：`internal/chains/tron/{address,client,finality,decoder,planner,scanner,trongrid}`、Base58 大小写保留、TRC-20 与原生 TRX 解码、`0xcd8690dc` 创世防混库、固化块与 `trongrid` 历史回填插件；待补：Nile 长时间入库与前端动态切换体验 | Nile 连续 3 块实测通过（28 笔真实 TRX 转账解码），引擎与数据库零修改 |
| **Stage 6：Solana 适配（对应 M5）** | ⏳ 待开发：`internal/chains/solana/`（Devnet → Mainnet）；Slot/Block/Tx/Meta 与 outer/inner instructions；SPL Token 解析；`confirmed`/`finalized` 策略 | 能解析已知测试交易，保留完整 Solana 原生结构，不伪装成 EVM Logs |
| **Stage 7：平台化与业务能力（对应 M6）** | 🚧 核心平台能力基本齐全：✅ `--mode=all|indexer|api`、✅ `AcquireAdvisoryLock`、✅ `erc721_transfer@v1` + `native_transfer@v1`、✅ `002_platform_tables.sql` + `003_backfill_jobs.sql`、✅ `tokenmeta.Worker` / `AddressReloader` / `webhook.Worker` / `backfill.Worker`（RPC 高度或时间区间 + Alchemy 全历史双模式）、✅ HMAC 登录鉴权 + `ports.AdminStore` 可视化 CRUD（监听地址 / Webhook / 死信队列 / 双模式补历史共 9 个 Vue 视图）；⏳ 待补：命中监听地址自动入队 `webhook_delivery`、RPC 多节点主备与限流、ERC-1155 | 可视化管理监听地址、Webhook、死信与历史回填；老地址可独立补全创世至今流水 |
| **后续按需扩展（E1～E8）** | BSC/Polygon/Base 等更多 EVM 网络、ETH 原生转账完善、DEX（Uniswap）Decoder、Bitcoin（UTXO 独立适配器）、自定义 ABI 事件规则、支付风控等 | 每项独立评审、迁移、单测、测试网验证后再上线 |

### Stage 1～4 细化进度勾选表

- [x] **Step 1**：补齐 `config/yaml_test.go`、`evm/*_test.go`、`scope_test.go`、`registry_test.go`、`ingestor_test.go`、`scheduler_test.go`、`memory/ingest_test.go`、`api/*_test.go`、`logging_test.go`、`metrics_test.go`
- [x] **Step 2**：API 错误脱敏（`internal error`）、严格游标校验、`/api/v1/status` 降级容错
- [x] **Step 3**：轻量 HTTP 请求日志中间件（`internal/api/middleware/logging.go` + 单测，已接入 `api.Server.WithLogger`）
- [x] **Step 4**：启动强校验 `chain_id`（`chain_network` 表 + `VerifyNetworkIdentity` + `EnsureNetwork` + Fail-Fast）
- [x] **Step 5**：`MAX_REORG_DEPTH` 安全阀、`ErrReorgTooDeep` 与 `parentHash` 统一回滚计数（`reorg_events`）
- [x] **Step 6**：`use_finalized_head` 可选原生 `finalized` 标签支持
- [x] **Step 7**：`BatchCallContext` 批量拉取区块头（`evm/client/client.go`）
- [x] **Step 8**：RPC 指数退避重试 + `FilterLogs` 自动二分拆批（`evm/client/retry.go` + `evm/scanner/scanner.go`）
- [x] **Step 9**：Keyset 游标分页（`GET /api/v1/transfers` + `idx_transfer_*_keyset` 组合索引）
- [x] **Step 10**：`logging.format: json` 与 `/metrics` Prometheus 文本指标
- [x] **Step 11a**：`tests/integration/postgres_test.go` 真实 PostgreSQL 集成测试（本地已通过）
- [x] **Step 11b**：GitHub Actions 增加 PostgreSQL Service 与前端 `npm run build` 检查（`.github/workflows/ci.yml`）
- [x] **Step 12**：完成 V2 多链骨架、YAML 双维度配置、`Scope`/`QueryPlanner`/`Decoder` 接口与 Registry、7 表嵌入式 SQL（纯中文注释）、多链 `Scheduler`、`indexer_task` 同步、`erc721_transfer@v1` 双任务实测、HMAC 登录鉴权与模块化 Vue 3 管理后台（`web/`）
- [x] **Step 13**：将 `AcquireAdvisoryLock` 接入 `main.go` 启动流程，补齐 `native_transfer@v1` 解码器（已注册），并新增 `/api/v1/chains` 与 `?network=` 多链切换
- [x] **Step 13b**：补齐 EVM 闭环能力：原生 ETH 按需扫描（`BatchNativeTxEvents` + `EVMScanner`）、ERC-20 元信息解析与 API/Vue `BigInt` 可读展示（`evm/tokenmeta`）、平台扩展表（`002_platform_tables.sql`：`watched_address` / `webhook_endpoint` / `webhook_delivery` / `failed_events`）、`AddressScope` 增量热加载器与 `internal/webhook` HMAC-SHA256 重试投递器
- [x] **Step 13c**：后台 Worker（`tokenmeta.Worker`、`AddressReloader`、`webhook.Worker`）接入 `cmd/indexer/main.go` 并支持 `ctx` 优雅退出；新增 `-tags=live` 验收测试并通过 **Sepolia 原生 ETH + 真实代币元信息回填** 与 **Ethereum Mainnet（`chain_id=1`）只读短窗口验收**（修复合并计划擦除合约白名单与原生事件 `ChainNetworkID=0` 两个实链缺陷）
- [x] **Step 13d**：新增管理后台可视化 CRUD（`ports.AdminStore` + `/watched-addresses`、`/webhooks`、`/dlq` 页面），并将 `cmd/indexer/main.go` 拆分为 `main.go`（39 行）、`bootstrap.go`、`workers.go`、`adapters.go`；全仓库核心结构体补齐中英双语字段注释
- [x] **Step 13e**：新增双模式独立历史回填（`003_backfill_jobs.sql`、`internal/chains/evm/blocktime`、`internal/chains/evm/alchemy`、`internal/engine/backfill` Worker、API `/api/v1/backfill-*` 及独立页面 `/backfill/rpc`、`/backfill/alchemy`）
- [x] **Step 13f**：回填升级为**多链插件化 + 跨任务自动去重**：新增 `HistoryProvider` / `HistoryProviderRegistry`（`provider.go`，预留 TRON `trongrid` / Solana `helius`）、Alchemy `canonicalEventIndex` 归一化（`"tx"` / 真实 `logIndex`）、`SaveBackfillBatch` 跨 `task_key` 自动查重（规范事件按 `(net, tx, event_index)`、`alc:` 按业务五元组兜底）、严格区分 `ALCHEMY_SEPOLIA_RPC_URL` / `ALCHEMY_MAINNET_RPC_URL`，前端按 `chainType` 动态切换资产选项
- [x] **Step 13g**：生产容错、全局防重与运维脚本加固：新增 `ErrHistoryPruned`（EIP-4444 `4444` 明确诊断与延长重试间隔）、`FailoverClient` 主备多 RPC 故障切换（`rpc_urls` 遇限流/超时/`4444`/`-32701` 自动切归档备节点）、`sync_gap` 表与双策略（`004_sync_gaps.sql`，`halt` / `skip_and_record` 相邻合并及 `/api/v1/sync-gaps` 接口）、修复 `bootstrap.go` 漏传 `StartBlock`、支持 `--mode=api` 挂载独立回填 Worker（专用 `backfill:<network>` 建议锁防与 `indexer` 双抢）、新增全局硬唯一索引 `005_transfer_global_unique.sql`（`uidx_chain_transfer_canonical_event`）与双向 `alc:` 五元组防重（实测 Sepolia 追块 410 块零缺口、跨地址回填零重复）、新增 `scripts/start-test.sh` / `scripts/start-prod.sh`
- [x] **Step 14**：完成 Stage 5（TRON Nile 适配器 `internal/chains/tron/`：Base58Check 编解码、全节点 HTTP 客户端、固化高度、TRC-20 / 原生 TRX 解码、失败交易过滤与 `trongrid` 历史回填插件，通过单测与 Nile 实链只读验收）
- [x] **Step 14b**：完成双主网实链验收与 TRON 性能优化：修复多任务扇出静默跳过、`tokenmeta.MetaResolver` 跨链共用、`ERC20/TRC20/SPL` 按链分类、全局多链切换（含只读历史链）、生产端口调整 `:28080`（避开本机 `:8080`）+ `vite preview.proxy`、`MinInterval` 限速 + `suspended for N s` 退避、`recentBlocks` 缓存去重拉块，以及 **1~5 个任意 TRC-20 合约自动下推 TronGrid `/v1/contracts/{addr}/events`（不支持时自动回退整块回执，实测主网单块 99 笔 USDT 零 429）**
- [x] **Step 15**：完成 Phase 3 **Solana 异构链适配器**（`internal/chains/solana/{client,finality,planner,scanner,decoder,helius}`）：支持 `getGenesisHash` 防混库、跳块（`-32007`/`-32009`）、`maxSupportedTransactionVersion: 1`、顶层 + CPI 内部指令（`system`/`spl-token`/`spl-token-2022`）、`meta.err != nil` 过滤、Base58 大小写保留（`SPL` / `SOL/9`）与 Helius 历史回填插件；同步前端 Solscan 跳转与 Helius 回填界面，并通过 Solana Devnet 实链验收（3 个 `finalized` Slot / 11 笔真实转账）

### 常用配置规则速查：`start_block` 与断点续扫（ETH / TRON 通用）

| 场景 | 行为说明 |
|---|---|
| 首次启动 + `start_block: 0` | 数据库 `indexer_cursor` 尚无该链游标时，从**最新安全块**开始采集（EVM 为确认缓冲/finalized 头；TRON 为 `/walletsolidity/getnowblock` 固化块） |
| 首次启动 + `start_block: > 0` | 从指定高度开始；同链开启多个任务时取启用任务中**最小的非零 `start_block`** |
| 停止几天后重启（已有游标） | 忽略 `start_block`，永远从数据库 `indexer_cursor` 记录的 **`last_scanned_height + 1`** 接着追到最新安全块（防误重置游标） |
| 已跑过但想补以前某段老块 | 不要改主游标，使用管理后台「补历史」独立回填（自动去重）；测试库想彻底重扫需先清空对应链的 `indexer_cursor` |

### 节点选型与免费额度实战速查（ETH / TRON / Solana）

- **主网实测结论**：
  - **ETH 主网（Alchemy Free 30M CUs/月）**：191 个 finalized 块 / 65,785 笔 ERC-20 & NFT + 420+ 代币补全仅消耗约 **43K CUs**（峰值 `64.7 / 500 CU/s`），稳态下基本可常驻；公共节点 `publicnode` 仅支持单块全量 `eth_getLogs`。
  - **TRON 主网（TronGrid Free）**：原生 `TRX`（`getnowblock` + `getblockbynum`）与按地址回填 `TRC-20` 可用；全网扫 `TRC-20`（`/wallet/gettransactioninfobyblocknum`）因单块 400+ 笔回执极易触发 `suspended for 30 s`，长期全量采集需升级 TronGrid Pro / QuickNode / GetBlock / Chainstack 或自建全节点。
  - **Solana（Stage 6）**：Devnet 免费畅通；主网 ~0.4s/Slot 且每 Slot 数千笔交易，全网扫必须上付费/私有节点，免费 Key 仅适合按地址/Mint 定向拉取（Alchemy / Helius）。
- **按地址规模选模式**：**< 50 地址**走逐地址 API 省 99% 流量；**500 ～ 10,000+ 地址**改走全网扫块 + `AddressScope` 内存 `O(1)` 过滤（1 万地址仅 < 1MB 内存，加到 10 万地址 RPC 成本不涨）；冷热分层可进一步压低免费额度消耗。

---

## 十一、我们的协作方式：AI 导师式 6 步开发法

每个小模块严格按以下 6 步推进，**绝不一次性堆出一大坨看不懂的代码**：

```mermaid
flowchart LR
    S1["1. 讲清楚原理 (解决什么问题/架构位置)"] --> S2["2. 分析设计 (接口/结构/异常)"]
    S2 --> S3["3. 逐段实现 (小步改代码 + 双语注释)"]
    S3 --> S4["4. 运行验证 (本地 Mac 跑测试/看结果)"]
    S4 --> S5["5. 代码审查 (检查设计与潜在坑)"]
    S5 --> S6["6. 理解验收 (能自己讲清逻辑再进下一步)"]
```

同时严格执行工程约束：
- 所有新增/修改的顶层函数、方法、结构体、接口和关键行内注释统一使用**中文 + 英文并列**格式；保留 `//go:embed`、`# syntax=` 等构建指令不动。
- 修改 `ports.IngestStore` 或 `ports.QueryStore` 时同步更新双实现（`IngestPostgresStore` 与 `IngestMemoryStore`）。
- 流程或表结构有变化时，**顺手同步更新本蓝图 [MULTI_CHAIN_BLUEPRINT.md](MULTI_CHAIN_BLUEPRINT.md)**（及本地架构与数据规范文档），保证图永远不过期。
- **Git 提交与推送永远由你本人执行**：我只改代码、跑验证、汇报摘要。

---

## 十二、扩展名词速查表

| 名词 | 大白话解释 |
|---|---|
| **Adapter（链适配器）** | 不同链的“翻译官”。屏蔽 EVM/TRON/Solana 各自的 RPC 连接方式差异。 |
| **Backfill（历史回填）** | 老地址或新合约补历史流水时，与实时主游标彻底分离的独立补拉任务（或一次性调用按地址历史 API）。 |
| **Dead Letter Table（死信表）** | 可选的异常登记表（`failed_events`），记录单个解析失败事件的定位信息与报错原因，便于修完 Bug 后精准重扫。 |
| **Scope（范围判定器）** | 决定“某个任务关心哪些事件”的规则对象（全量 / 指定合约 / 指定地址 / AND-OR 组合）。 |
| **Query Planner（查询计划器）** | 把 Scope 翻译成某条链最省流量的 RPC 查询参数（比如先让节点过滤合约地址）。 |
| **Decoder（解码器）** | 把一堆十六进制字节翻译成人类和业务能看懂的结构化记录（如谁给谁转了多少 USDT）。 |
| **Registry（静态注册表）** | Go 程序启动时登记“系统里有哪些 Scope 和 Decoder”的通讯录，按名字查找使用。 |
| **Slot / Commitment** | Solana 里的出块时间槽和确认级别（`confirmed` / `finalized`），和 EVM 的 `block_number` + `confirmations` 类似但不完全相同。 |
| **UTXO** | Bitcoin 使用的“未花费交易输出”记账模型，和以太坊的“账户余额”模型完全不同。 |
| **Advisory Lock（咨询锁）** | PostgreSQL 提供的一把应用层“门锁”，防止两个 `indexer` 实例同时启动抢着写同一条游标。 |
| **Fail-Fast（快速失败）** | 启动时发现配置错、链 ID 错、缺密钥，立刻报错停机，绝不硬着头皮写脏数据。 |
| **Keyset 游标分页** | 用上一页最后一条的 `(高度, 序号)` 定位下一页，数据到千万行也秒查。 |

---

## 十三、生产上线门禁清单（Production Readiness）

任何一条链切到 `production` 主网前逐项核对：

- [ ] CI 全绿（含真实 PostgreSQL 集成测试与 `-race` 检查）
- [ ] 使用不可变版本标签构建的同一份 Docker 镜像，已在测试网通过验收
- [ ] 独立生产数据库已创建并确认定期备份机制，**未从测试库复制任何数据或游标**
- [ ] 独立商业 RPC 凭据已通过 Secret 注入，日志中无任何明文密钥
- [ ] `chain_id` / `genesis_hash` 启动强校验通过
- [ ] 明确审核过 `START_BLOCK`（严禁生产默认从创世块全扫）、目标任务与 Scope
- [ ] 分链 Finality 与 `MAX_REORG_DEPTH` 策略已配置并验证告警
- [ ] JSON 日志、`/metrics` 指标（延迟、错误率、Reorg、RPC 耗时）已接入监控与告警
- [ ] 已验证：断网重连、限流重试、优雅停机、重启断点续扫、异常回滚保护
