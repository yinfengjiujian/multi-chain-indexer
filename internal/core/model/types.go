package model

import "math/big"

// ChainType 定义平台支持的区块链家族类型。
// ChainType defines supported blockchain family identifiers.
type ChainType string

const (
	// ChainTypeEVM 表示以太坊及兼容 EVM 网络（如 Ethereum、BSC、Polygon、Base）。
	// ChainTypeEVM represents Ethereum and EVM-compatible networks (e.g., Ethereum, BSC, Polygon, Base).
	ChainTypeEVM ChainType = "evm"
	// ChainTypeTRON 表示波场 TRON 网络。
	// ChainTypeTRON represents the TRON network.
	ChainTypeTRON ChainType = "tron"
	// ChainTypeSolana 表示 Solana 网络。
	// ChainTypeSolana represents the Solana network.
	ChainTypeSolana ChainType = "solana"
)

// Environment 定义部署运行环境，与具体链网络严格解耦。
// Environment defines the deployment runtime environment, decoupled from chain networks.
type Environment string

const (
	// EnvTest 表示测试环境（如 Sepolia / Nile / Devnet）。
	// EnvTest represents the test environment (e.g., Sepolia / Nile / Devnet).
	EnvTest Environment = "test"
	// EnvProduction 表示正式生产环境（主网）。
	// EnvProduction represents the production environment (mainnet).
	EnvProduction Environment = "production"
)

// FinalityStatus 描述区块或交易在链上的最终性生命周期状态。
// FinalityStatus describes the finality lifecycle state of a block or transaction.
type FinalityStatus string

const (
	// FinalityPending 表示刚拉取、尚未达到确认缓冲的区块。
	// FinalityPending indicates a newly fetched block that has not reached confirmation lag.
	FinalityPending FinalityStatus = "pending"
	// FinalityConfirmed 表示已达到确认数或 confirmed 级别的区块。
	// FinalityConfirmed indicates a block meeting confirmation count or confirmed commitment.
	FinalityConfirmed FinalityStatus = "confirmed"
	// FinalityFinalized 表示链上已最终敲定、几乎不可能回滚的区块。
	// FinalityFinalized indicates a block finalized by chain consensus.
	FinalityFinalized FinalityStatus = "finalized"
	// FinalityOrphaned 表示因分叉重组（Reorg）作废的非规范链区块。
	// FinalityOrphaned indicates a non-canonical block invalidated by a reorg.
	FinalityOrphaned FinalityStatus = "orphaned"
)

// TransferType 定义跨链统一转账记录的资产类型。
// TransferType defines the asset category of a normalized transfer record.
type TransferType string

const (
	// TransferTypeNative 表示链原生币转账（如 ETH / TRX / SOL）。
	// TransferTypeNative represents native coin transfers (e.g., ETH / TRX / SOL).
	TransferTypeNative TransferType = "NATIVE"
	// TransferTypeToken 表示同质化代币转账（如 ERC-20 / TRC-20 / SPL Token）。
	// TransferTypeToken represents fungible token transfers (e.g., ERC-20 / TRC-20 / SPL Token).
	TransferTypeToken TransferType = "TOKEN"
	// TransferTypeNFT 表示非同质化代币转移（如 ERC-721 / ERC-1155）。
	// TransferTypeNFT represents non-fungible token transfers (e.g., ERC-721 / ERC-1155).
	TransferTypeNFT TransferType = "NFT"
)

// NativeTokenAddress 是公共 Token 表中表示链原生币的统一哨兵地址。
// NativeTokenAddress is the sentinel address representing native coins in the unified token table.
const NativeTokenAddress = "NATIVE"

// NetworkIdentity 表示 RPC 节点实际返回的网络身份，用于启动阶段防混库强校验。
// NetworkIdentity represents the actual network identity returned by an RPC node for startup validation.
type NetworkIdentity struct {
	// 区块链家族类型（evm / tron / solana）。
	// Blockchain family type (evm / tron / solana).
	ChainType ChainType
	// 全局唯一网络标识（如 ethereum-sepolia）。
	// Globally unique network key (e.g., ethereum-sepolia).
	Network string
	// 链原生 ID（EVM 如 11155111 / 1）。
	// Native chain identifier (e.g., 11155111 / 1 on EVM).
	NativeChainID string
	// 创世区块哈希，防止同 chain_id 的私有分叉混淆。
	// Genesis block hash preventing confusion between forks sharing a chain ID.
	GenesisHash string
}

// RawBlock 是仅在内存中流转的区块摘要载体，默认不落盘冗余原始 JSON。
// RawBlock is the in-memory block summary envelope; raw JSON is not persisted by default.
type RawBlock struct {
	// 数据库 chain_network.id 外键。
	// Surrogate chain_network.id foreign key.
	ChainNetworkID uint64
	// 区块链家族类型。
	// Blockchain family type.
	ChainType ChainType
	// 区块高度（Solana 为 Slot）。
	// Block height (or Slot on Solana).
	Height uint64
	// 区块哈希（EVM 统一小写 0x...）。
	// Block hash (lowercased 0x... on EVM).
	Hash string
	// 父区块哈希，用于连续性校验与 Reorg 分叉检测。
	// Parent block hash for continuity and reorg detection.
	ParentHash string
	// 出块时间戳（Unix 秒）。
	// Block timestamp in Unix seconds.
	Timestamp uint64
	// 最终性状态（pending / confirmed / finalized / orphaned）。
	// Finality lifecycle status.
	Finality FinalityStatus
}

// RawEvent 是传递给 Scope.Match 与 Decoder.Decode 的跨链统一原始事件外壳。
// RawEvent is the chain-agnostic raw event envelope passed to Scope.Match and Decoder.Decode.
type RawEvent struct {
	// 所属链网络 ID。
	// Owning chain network ID.
	ChainNetworkID uint64
	// 区块链家族类型。
	// Blockchain family type.
	ChainType ChainType
	// 所在区块高度。
	// Block height containing the event.
	BlockHeight uint64
	// 所在区块哈希。
	// Block hash containing the event.
	BlockHash string
	// 所在交易哈希（Solana 为 signature）。
	// Transaction hash (signature on Solana).
	TxHash string
	// 交易在区块内的序号。
	// Transaction index within the block.
	TxIndex uint
	// 事件定位标识（EVM 日志为 logIndex，原生转账固定为 "tx"）。
	// Event position string (logIndex for EVM logs, "tx" for native sends).
	EventIndex string
	// 发出事件的合约地址（原生转账为空）。
	// Emitting contract address (empty for native transfers).
	ContractAddr string
	// 涉及的参与方地址列表（供 AddressScope 内存 O(1) 匹配）。
	// Participant addresses used by AddressScope matching.
	Participants []string
	// 事件类型标识（EVM 日志为 Topic[0]，原生转账为 evm:native_transfer）。
	// Event topic or type tag (Topic[0] for logs, evm:native_transfer for native sends).
	TopicOrType string
	// 链原生事件载荷（如 *mapper.LogPayload 或 *decoder.NativeTransferPayload）。
	// Chain-native payload struct passed to decoders.
	Payload any
}

// QueryPlan 表示由 QueryPlanner 生成并由 PlanMerger 合并后的链原生查询提示集合。
// QueryPlan holds chain-native filter hints generated by QueryPlanner and merged by PlanMerger.
type QueryPlan struct {
	// 查询起始区块高度（闭区间）。
	// Inclusive start block height.
	FromHeight uint64
	// 查询结束区块高度（闭区间）。
	// Inclusive end block height.
	ToHeight uint64
	// 是否需要无合约限制的全量扫描。
	// Whether an unrestricted contract scan is required.
	FullScan bool
	// 可下推给 RPC 的合约地址白名单（并集）。
	// Deduplicated contract address allowlist pushed down to RPC.
	Contracts []string
	// 需要采集的事件 Topic 或类型并集（如 Transfer Topic[0] / evm:native_transfer）。
	// Union of topics or event types to fetch.
	TopicsOrTypes []string
	// 可选的地址提示列表。
	// Optional address filter hints.
	Addresses []string
	// 预留给异构链的扩展查询参数。
	// Optional chain-specific extension hints.
	Extra map[string]any
}

// DecodedTransfer 表示解释器产出的跨链统一转账领域记录。
// DecodedTransfer represents a normalized transfer record emitted by a decoder.
type DecodedTransfer struct {
	// 所属链网络 ID。
	// Owning chain network ID.
	ChainNetworkID uint64
	// 区块高度。
	// Block height.
	BlockHeight uint64
	// 区块哈希。
	// Block hash.
	BlockHash string
	// 交易哈希。
	// Transaction hash.
	TxHash string
	// 交易在区块内序号。
	// Transaction index within the block.
	TxIndex uint
	// 事件定位标识（防止同笔交易多条事件冲突）。
	// Unique event locator within the transaction.
	EventIndex string
	// 代币合约地址（原生币固定为 "NATIVE"）。
	// Token contract address (or "NATIVE" sentinel for native coins).
	TokenAddress string
	// 转出方地址。
	// Sender address.
	FromAddress string
	// 接收方地址。
	// Recipient address.
	ToAddress string
	// 最小单位精确金额（使用 *big.Int 保留 uint256 精度，严禁 float64）。
	// Exact integer amount in base units (*big.Int preserves uint256 precision).
	Amount *big.Int
	// 资产类别（NATIVE / TOKEN / NFT）。
	// Asset category (NATIVE / TOKEN / NFT).
	TransferType TransferType
	// 解析本条记录的解码器名称。
	// Name of the decoder that emitted this record.
	DecoderName string
	// 解码器版本号，便于历史重放溯源。
	// Decoder version string for replay traceability.
	DecoderVersion string
	// TokenSymbol 与 TokenDecimals 在查询阶段从 chain_token 关联填充（可选）。
	// TokenSymbol and TokenDecimals are optionally enriched from chain_token on read queries.
	TokenSymbol   string
	TokenDecimals int
}

// TokenMeta 描述已解析的代币/原生币元信息，用于更新 chain_token 表与展示层格式化。
// TokenMeta holds resolved token or native coin metadata persisted to chain_token.
type TokenMeta struct {
	// 代币合约地址（原生币为 "NATIVE"）。
	// Token contract address (or "NATIVE").
	ContractAddress string
	// 代币符号（如 USDC / ETH）。
	// Token symbol (e.g., USDC / ETH).
	Symbol string
	// 代币全称。
	// Token full name.
	Name string
	// 小数位数（如 ETH=18，USDC=6）。
	// Token decimal places.
	Decimals int
	// 资产标准（NATIVE / ERC20 / ERC721）。
	// Token standard label.
	TokenType string
}

// DecodedRecord 封装单条解码结果及其可选的链专属扩展数据。
// DecodedRecord wraps a single decoded record with optional chain-specific extension data.
type DecodedRecord struct {
	// 解码结果类别标识（如 erc20_transfer）。
	// Record kind identifier (e.g., erc20_transfer).
	Kind string
	// 跨链统一转账记录（非转账类事件可为空）。
	// Normalized transfer payload, if applicable.
	Transfer *DecodedTransfer
	// 可选的链专属扩展数据（如 ERC-721 tokenId）。
	// Optional chain/protocol-specific extension payload.
	Extension any
	// 解码器完整标识（如 evm/erc20_transfer@v1）。
	// Full decoder key (e.g., evm/erc20_transfer@v1).
	DecoderKey string
}

// TaskCommit 封装单个索引任务在本轮批次中产出的解码记录与新游标进度。
// TaskCommit carries the decoded records and updated cursor tip for one indexing task in a batch.
type TaskCommit struct {
	// 索引任务唯一标识。
	// Unique task key.
	TaskKey string
	// 本批该任务解码出的全部记录。
	// All decoded records produced by this task for the batch.
	Records []DecodedRecord
	// 提交后游标推进到的最新区块高度。
	// New committed tip height for this task.
	LastBlock uint64
	// 提交后游标对应的区块哈希。
	// Block hash at LastBlock.
	LastHash string
}

// DecodedTransferFilter 定义 Keyset 游标分页查询转账记录的筛选参数。
// DecodedTransferFilter defines filter and keyset pagination parameters for decoded transfer queries.
type DecodedTransferFilter struct {
	// 必选：所属链网络 ID。
	// Required owning chain network ID.
	ChainNetworkID uint64
	// 可选：按命中任务筛选，不限于首次写入任务。
	// Optional matching task, not necessarily the first writer.
	TaskKey string
	// 可选：按转出或接收地址筛选。
	// Optional sender or recipient address filter.
	Address string
	// 可选：按代币合约地址筛选。
	// Optional token contract filter.
	TokenAddress string
	// 每页最大返回条数（1..200，默认 50）。
	// Maximum number of rows returned per page.
	Limit int
	// Keyset 翻页游标区块高度。
	// Keyset pagination cursor block height.
	CursorBlock uint64
	// Keyset 翻页游标记录主键 ID。
	// Keyset pagination cursor row ID.
	CursorID int64
	// 是否携带了有效的 Keyset 翻页游标。
	// Whether a keyset cursor is active.
	HasCursor bool
}

// StoredTransfer 表示带单调自增 ID 的已存储转账记录，供 Keyset 游标稳定翻页。
// StoredTransfer represents a persisted decoded transfer with a monotonic ID for stable keyset pagination.
type StoredTransfer struct {
	// 数据库自增主键 ID（Keyset 分页第二键）。
	// Monotonic row ID used as the keyset tie-breaker.
	ID int64
	// 首次写入本条流水的任务标识。
	// Task key that first persisted this transfer.
	TaskKey string
	// 已记录的全部命中任务标识。
	// All recorded task keys that matched this transfer.
	TaskKeys []string
	// 标准化转账记录详情。
	// Persisted decoded transfer record.
	Transfer DecodedTransfer
}

// TaskSpec 描述需要同步登记到 indexer_task 表的任务配置快照。
// TaskSpec describes a task declaration snapshot synced into the indexer_task registry table.
type TaskSpec struct {
	// 网络内唯一任务标识。
	// Unique task key within the network.
	TaskKey string
	// 绑定的解码器名称。
	// Bound decoder name.
	DecoderName string
	// 绑定的解码器版本。
	// Bound decoder version.
	DecoderVersion string
	// 过滤规则名称（full / contract / address / composite）。
	// Scope filter name.
	ScopeName string
	// 过滤规则参数快照（存入 JSONB）。
	// Scope filter parameter map persisted as JSONB.
	ScopeParams map[string]any
	// 首次启动起始区块高度（0 表示从安全头开始）。
	// Initial start block height (0 starts from safe head).
	StartHeight uint64
	// 任务是否启用。
	// Whether the task is enabled.
	Enabled bool
}

// TaskOverview 汇总任务配置与对应的最新游标进度及 Reorg 回滚次数，供 /api/v1/tasks 展示。
// TaskOverview combines task configuration with its latest cursor progress and reorg count for /api/v1/tasks.
type TaskOverview struct {
	// 任务标识。
	// Task key identifier.
	TaskKey string `json:"taskKey"`
	// 解码器名称。
	// Decoder name.
	DecoderName string `json:"decoderName"`
	// 解码器版本。
	// Decoder version.
	DecoderVersion string `json:"decoderVersion"`
	// 过滤规则名称。
	// Scope name.
	ScopeName string `json:"scopeName"`
	// 是否启用。
	// Whether the task is enabled.
	Enabled bool `json:"enabled"`
	// 最新已提交游标高度。
	// Last committed scanned block height.
	LastScannedHeight uint64 `json:"lastScannedHeight"`
	// 最新已提交游标区块哈希。
	// Last committed block hash.
	LastBlockHash string `json:"lastBlockHash"`
	// 累计分叉回滚次数。
	// Cumulative reorg rollback count.
	ReorgEvents uint64 `json:"reorgEvents"`
}

// ChainNetworkInfo 描述已登记在 chain_network 表中的链网络摘要（供多链查询切换与历史只读查看）。
// ChainNetworkInfo describes a chain network persisted in chain_network for multi-chain listing and switching.
type ChainNetworkInfo struct {
	// 数据库 chain_network.id 主键。
	// Surrogate chain_network.id primary key.
	ID uint64 `json:"chainNetworkId"`
	// 链家族类型（evm / tron / solana）。
	// Blockchain family type.
	ChainType ChainType `json:"chainType"`
	// 全局唯一网络键名（如 ethereum-sepolia / tron-nile）。
	// Globally unique network key.
	Network string `json:"network"`
	// 链原生 ID 或创世短标识。
	// Native chain ID or genesis short identifier.
	NativeChainID string `json:"nativeChainId,omitempty"`
	// 创世区块哈希。
	// Genesis block hash.
	GenesisHash string `json:"genesisHash,omitempty"`
}
