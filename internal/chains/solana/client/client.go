package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	coreerrors "github.com/yinfengjiujian/multi-chain-indexer/internal/core/errors"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/ports"
)

// 编译期断言，确保 Client 实现 ChainAdapter 与 FinalizedHeightProvider 接口。
// Compile-time assertions ensuring Client satisfies ChainAdapter and FinalizedHeightProvider.
var (
	_ ports.ChainAdapter            = (*Client)(nil)
	_ ports.FinalizedHeightProvider = (*Client)(nil)
)

const (
	// CommitmentConfirmed 表示 Solana 超级多数投票确认级别（通常 0.4~1s）。
	// CommitmentConfirmed represents Solana confirmed commitment level.
	CommitmentConfirmed = "confirmed"
	// CommitmentFinalized 表示 Solana 不可逆最终确认级别。
	// CommitmentFinalized represents Solana finalized commitment level.
	CommitmentFinalized = "finalized"

	// rpcErrSlotSkipped 表示目标 Slot 被跳过或已裁剪（Solana 非错误场景，可安全跳过）。
	// rpcErrSlotSkipped indicates a skipped or unavailable Solana slot.
	rpcErrSlotSkipped = -32007
	// rpcErrSlotSkippedOrMissing 表示目标 Slot 不存在（历史空洞或跳过）。
	// rpcErrSlotSkippedOrMissing indicates a missing/skipped Solana slot.
	rpcErrSlotSkippedOrMissing = -32009
)

// ErrSlotSkipped 表示请求的 Solana Slot 被验证者跳过或不可用。
// ErrSlotSkipped signals that a requested Solana slot was skipped or missing.
var ErrSlotSkipped = errors.New("solana slot skipped or missing")

// Options 配置 Solana JSON-RPC 客户端的确认级别、超时、限速与重试参数。
// Options configures commitment, timeouts, pacing, and retry behavior for the Solana RPC client.
type Options struct {
	// 逻辑网络标识（如 solana-devnet / solana-mainnet）。
	// Logical network key (e.g., solana-devnet / solana-mainnet).
	Network string
	// 默认确认级别（confirmed 或 finalized；默认 confirmed）。
	// Default commitment level (confirmed or finalized; defaults to confirmed).
	Commitment string
	// 单次 HTTP 请求超时时间（默认 15s）。
	// Per-request HTTP timeout (default 15s).
	RPCTimeout time.Duration
	// 可重试错误（429 / 5xx / 网络抖动）最大重试次数（默认 3）。
	// Maximum retries for transient HTTP/RPC errors (default 3).
	MaxRetries int
	// 初始退避延迟（默认 300ms）。
	// Initial retry backoff delay (default 300ms).
	BaseDelay time.Duration
	// 最大退避延迟（默认 8s）。
	// Maximum retry backoff delay (default 8s).
	MaxDelay time.Duration
	// 两次出站请求间的最小间隔（默认 100ms；负数禁用）。
	// Minimum delay between outbound requests (default 100ms; negative disables).
	MinInterval time.Duration
	// 可选自定义 HTTP 客户端（单测注入）。
	// Optional custom HTTP client for testing.
	HTTPClient *http.Client
}

// Block 描述 getBlock(encoding: "jsonParsed") 返回的区块核心结构。
// Block models a Solana block returned by getBlock with jsonParsed encoding.
type Block struct {
	// 父区块哈希（Base58，大小写敏感）。
	// Previous blockhash (case-sensitive Base58).
	PreviousBlockhash string `json:"previousBlockhash"`
	// 当前区块哈希（Base58，大小写敏感）。
	// Current blockhash (case-sensitive Base58).
	Blockhash string `json:"blockhash"`
	// 父 Slot 高度（用于跳块连续性判定）。
	// Parent slot number (may be less than slot-1 when slots are skipped).
	ParentSlot uint64 `json:"parentSlot"`
	// 当前区块高度（由调用方按请求 Slot 填入）。
	// Slot number populated by caller from the requested slot.
	Slot uint64 `json:"-"`
	// 出块时间（Unix 秒，可能为空）。
	// Unix block time in seconds (nullable).
	BlockTime *int64 `json:"blockTime"`
	// 区块内交易列表。
	// Transactions contained in the block.
	Transactions []BlockTransaction `json:"transactions"`
}

// BlockTransaction 封装单笔 Solana 交易及其执行元信息。
// BlockTransaction wraps a Solana transaction and its execution metadata.
type BlockTransaction struct {
	// 解析后的交易体。
	// Decoded transaction envelope.
	Transaction ParsedTransaction `json:"transaction"`
	// 交易执行结果与内部指令元信息。
	// Execution outcome and inner instructions metadata.
	Meta *TransactionMeta `json:"meta"`
}

// ParsedTransaction 描述 jsonParsed 格式的交易签名与消息体。
// ParsedTransaction models a jsonParsed Solana transaction.
type ParsedTransaction struct {
	// 交易签名列表（首项为交易唯一标识 signature）。
	// Transaction signatures (first element is the canonical tx signature).
	Signatures []string `json:"signatures"`
	// 交易消息内容。
	// Transaction message body.
	Message ParsedMessage `json:"message"`
}

// ParsedMessage 描述交易消息中的账户列表与顶层指令列表。
// ParsedMessage holds account keys and top-level instructions.
type ParsedMessage struct {
	// 按余额 accountIndex 排列的账户（jsonParsed 包含地址表加载项）。
	// Accounts in balance accountIndex order, including jsonParsed lookup-table entries.
	AccountKeys []AccountKey `json:"accountKeys"`
	// 顶层指令列表。
	// Top-level instructions.
	Instructions []Instruction `json:"instructions"`
}

// AccountKey 保存 jsonParsed 消息账户项的公钥。
// AccountKey holds the public key of a jsonParsed message account.
type AccountKey struct {
	Pubkey string `json:"pubkey"`
}

// TokenBalance 将余额记录的 mint 关联到交易账户下标；缺失下标不代表零。
// TokenBalance links a balance mint to a transaction account index; an absent index is not zero.
type TokenBalance struct {
	AccountIndex *int   `json:"accountIndex"`
	Mint         string `json:"mint"`
}

// TransactionMeta 描述交易执行错误、代币余额与 CPI 内部指令。
// TransactionMeta captures execution status, token balances, and inner (CPI) instructions.
type TransactionMeta struct {
	PreTokenBalances  []TokenBalance `json:"preTokenBalances"`
	PostTokenBalances []TokenBalance `json:"postTokenBalances"`
	// 非 nil 表示交易链上执行失败（索引器严格过滤）。
	// Non-nil indicates an on-chain failed transaction (filtered out).
	Err any `json:"err"`
	// 交易内跨程序调用（CPI）产生的内部指令分组。
	// Cross-program invocation inner instruction groups.
	InnerInstructions []InnerInstructionGroup `json:"innerInstructions"`
}

// InnerInstructionGroup 对应某条顶层指令触发的一组内部指令。
// InnerInstructionGroup groups inner instructions emitted by a single outer instruction.
type InnerInstructionGroup struct {
	// 触发该组 CPI 的顶层指令下标。
	// Outer instruction index.
	Index int `json:"index"`
	// 内部指令数组。
	// Emitted inner instructions.
	Instructions []Instruction `json:"instructions"`
}

// Instruction 描述 jsonParsed 格式的单条 Solana 指令（支持 parsed 结构化对象）。
// Instruction models a single jsonParsed Solana instruction.
type Instruction struct {
	// 程序简称（如 "system"、"spl-token"、"spl-token-2022"）。
	// Program label (e.g., "system", "spl-token").
	Program string `json:"program"`
	// 程序 ID（Base58）。
	// Program public key (Base58).
	ProgramID string `json:"programId"`
	// 已解析指令载荷（未识别程序可能为 null）。
	// Structured parsed payload (may be null for unparsed programs).
	Parsed json.RawMessage `json:"parsed"`
}

// ParsedBody 对应 instruction.parsed 通用结构（type + info）。
// ParsedBody models the generic {type, info} shape inside instruction.parsed.
type ParsedBody struct {
	// 指令类型（如 "transfer"、"transferChecked"）。
	// Instruction type (e.g., "transfer", "transferChecked").
	Type string `json:"type"`
	// 指令参数键值对。
	// Instruction arguments map.
	Info map[string]any `json:"info"`
}

// rpcRequest 描述标准 JSON-RPC 2.0 请求包。
// rpcRequest models a JSON-RPC 2.0 request envelope.
type rpcRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int    `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

// rpcError 描述 JSON-RPC 2.0 错误对象。
// rpcError models a JSON-RPC 2.0 error object.
type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// rpcResponse 描述标准 JSON-RPC 2.0 响应包。
// rpcResponse models a JSON-RPC 2.0 response envelope.
type rpcResponse struct {
	Result json.RawMessage `json:"result"`
	Error  *rpcError       `json:"error"`
}

// Client 封装 Solana HTTP JSON-RPC 调用，支持限速、退避重试与跳块识别。
// Client wraps Solana HTTP JSON-RPC calls with pacing, retries, and skipped-slot classification.
type Client struct {
	// 节点 RPC 完整 URL（含可选 API Key 查询串，禁止写入日志）。
	// Full RPC URL (may carry API key; never log verbatim).
	endpoint string
	// 客户端运行选项。
	// Client configuration.
	opts Options
	// 底层 HTTP 客户端。
	// Underlying HTTP client.
	httpClient *http.Client
	// 互斥锁保护最小请求间隔时间戳。
	// Mutex guarding outbound pacing state.
	mu sync.Mutex
	// 上次请求发起时间。
	// Timestamp of the previous request.
	lastReq time.Time
}

// NewClient 创建 Solana JSON-RPC 客户端实例。
// NewClient constructs a Solana JSON-RPC client.
func NewClient(endpoint string, opts Options) (*Client, error) {
	u := strings.TrimSpace(endpoint)
	if u == "" {
		return nil, fmt.Errorf("%w: solana rpc url must not be empty", coreerrors.ErrFatalConfig)
	}
	comm := strings.ToLower(strings.TrimSpace(opts.Commitment))
	if comm != CommitmentFinalized {
		comm = CommitmentConfirmed
	}
	opts.Commitment = comm
	if opts.RPCTimeout <= 0 {
		opts.RPCTimeout = 15 * time.Second
	}
	if opts.MaxRetries < 0 {
		opts.MaxRetries = 0
	}
	if opts.BaseDelay <= 0 {
		opts.BaseDelay = 300 * time.Millisecond
	}
	if opts.MaxDelay <= 0 {
		opts.MaxDelay = 8 * time.Second
	}
	if opts.MinInterval == 0 {
		opts.MinInterval = 100 * time.Millisecond
	}
	hc := opts.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: opts.RPCTimeout}
	}
	return &Client{endpoint: u, opts: opts, httpClient: hc}, nil
}

// ChainType 返回固定家族标识 solana。
// ChainType returns model.ChainTypeSolana.
func (c *Client) ChainType() model.ChainType { return model.ChainTypeSolana }

// Network 返回配置的逻辑网络标识。
// Network returns the configured logical network key.
func (c *Client) Network() string { return c.opts.Network }

// Commitment 返回当前客户端配置的确认级别。
// Commitment returns the configured commitment level.
func (c *Client) Commitment() string { return c.opts.Commitment }

// Close 释放底层空闲连接。
// Close closes idle HTTP connections.
func (c *Client) Close() error {
	if c.httpClient != nil {
		c.httpClient.CloseIdleConnections()
	}
	return nil
}

// NetworkIdentity 调用 getGenesisHash 返回创世哈希用于启动防混库强校验（保留 Base58 大小写）。
// NetworkIdentity queries getGenesisHash to verify network identity and prevent cross-network corruption.
func (c *Client) NetworkIdentity(ctx context.Context) (model.NetworkIdentity, error) {
	var genesis string
	if err := c.call(ctx, "getGenesisHash", nil, &genesis); err != nil {
		return model.NetworkIdentity{}, err
	}
	genesis = strings.TrimSpace(genesis)
	if genesis == "" {
		return model.NetworkIdentity{}, fmt.Errorf("%w: empty solana genesis hash", coreerrors.ErrRetryable)
	}
	return model.NetworkIdentity{
		ChainType:     model.ChainTypeSolana,
		Network:       c.opts.Network,
		NativeChainID: genesis,
		GenesisHash:   genesis,
	}, nil
}

// LatestHeight 返回默认确认级别下的最新 Slot 高度。
// LatestHeight returns the current slot under the configured commitment level.
func (c *Client) LatestHeight(ctx context.Context) (uint64, error) {
	return c.GetSlot(ctx, c.opts.Commitment)
}

// FinalizedHeight 返回 Solana 不可逆 finalized 确认级别下的 Slot 高度。
// FinalizedHeight returns the latest finalized slot height.
func (c *Client) FinalizedHeight(ctx context.Context) (uint64, error) {
	return c.GetSlot(ctx, CommitmentFinalized)
}

// GetSlot 按指定确认级别查询当前最新 Slot。
// GetSlot queries the current slot for the given commitment level.
func (c *Client) GetSlot(ctx context.Context, commitment string) (uint64, error) {
	if commitment == "" {
		commitment = c.opts.Commitment
	}
	var slot uint64
	if err := c.call(ctx, "getSlot", []any{map[string]any{"commitment": commitment}}, &slot); err != nil {
		return 0, err
	}
	return slot, nil
}

// GetBlocks 查询闭区间 [startSlot, endSlot] 内实际出块的 Slot 列表（自动排除跳块）。
// GetBlocks returns confirmed/finalized slot numbers produced within [startSlot, endSlot].
func (c *Client) GetBlocks(ctx context.Context, startSlot, endSlot uint64) ([]uint64, error) {
	if startSlot > endSlot {
		return nil, nil
	}
	var slots []uint64
	params := []any{startSlot, endSlot, map[string]any{"commitment": c.opts.Commitment}}
	if err := c.call(ctx, "getBlocks", params, &slots); err != nil {
		return nil, err
	}
	return slots, nil
}

// GetBlock 拉取指定 Slot 的 jsonParsed 完整区块；若 Slot 被跳过则返回 ErrSlotSkipped。
// GetBlock fetches a jsonParsed Solana block for slot, returning ErrSlotSkipped when skipped.
func (c *Client) GetBlock(ctx context.Context, slot uint64) (Block, error) {
	cfg := map[string]any{
		"encoding":                       "jsonParsed",
		"transactionDetails":             "full",
		"rewards":                        false,
		"commitment":                     c.opts.Commitment,
		"maxSupportedTransactionVersion": 1,
	}
	var raw json.RawMessage
	if err := c.call(ctx, "getBlock", []any{slot, cfg}, &raw); err != nil {
		return Block{}, err
	}
	if len(raw) == 0 || string(raw) == "null" {
		return Block{}, fmt.Errorf("%w: slot %d", ErrSlotSkipped, slot)
	}
	var blk Block
	if err := json.Unmarshal(raw, &blk); err != nil {
		return Block{}, fmt.Errorf("decode solana block %d: %w", slot, err)
	}
	blk.Slot = slot
	return blk, nil
}

// BlockToRawBlock 将 Solana Block 转换为跨链统一 RawBlock（保留 Base58 区块哈希大小写）。
// BlockToRawBlock converts a Solana Block into model.RawBlock preserving Base58 hash casing.
func BlockToRawBlock(netID uint64, blk Block, finality model.FinalityStatus) model.RawBlock {
	var ts uint64
	if blk.BlockTime != nil && *blk.BlockTime > 0 {
		ts = uint64(*blk.BlockTime)
	}
	return model.RawBlock{
		ChainNetworkID: netID,
		Height:         blk.Slot,
		Hash:           strings.TrimSpace(blk.Blockhash),
		ParentHash:     strings.TrimSpace(blk.PreviousBlockhash),
		Timestamp:      ts,
		Finality:       finality,
	}
}

// call 发送带限速与指数退避重试的 JSON-RPC 2.0 POST 请求。
// call executes a paced, retried JSON-RPC 2.0 POST call.
func (c *Client) call(ctx context.Context, method string, params any, dst any) error {
	payload, err := json.Marshal(rpcRequest{JSONRPC: "2.0", ID: 1, Method: method, Params: params})
	if err != nil {
		return err
	}
	var lastErr error
	for attempt := 0; attempt <= c.opts.MaxRetries; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := c.waitRateLimit(ctx); err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(payload))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")

		resp, err := c.httpClient.Do(req)
		if err != nil {
			lastErr = fmt.Errorf("%w: solana rpc %s: %v", coreerrors.ErrRetryable, method, err)
			if attempt < c.opts.MaxRetries {
				if se := sleepBackoff(ctx, c.backoffFor(attempt)); se != nil {
					return se
				}
				continue
			}
			return lastErr
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
		_ = resp.Body.Close()
		if readErr != nil {
			lastErr = fmt.Errorf("%w: read solana %s response: %v", coreerrors.ErrRetryable, method, readErr)
			if attempt < c.opts.MaxRetries {
				if se := sleepBackoff(ctx, c.backoffFor(attempt)); se != nil {
					return se
				}
				continue
			}
			return lastErr
		}

		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
			lastErr = fmt.Errorf("%w: solana %s returned HTTP %d", coreerrors.ErrRetryable, method, resp.StatusCode)
			if attempt < c.opts.MaxRetries {
				delay := c.retryDelay(resp.Header.Get("Retry-After"), attempt)
				if se := sleepBackoff(ctx, delay); se != nil {
					return se
				}
				continue
			}
			return lastErr
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return fmt.Errorf("solana %s returned HTTP %d", method, resp.StatusCode)
		}

		var env rpcResponse
		if err := json.Unmarshal(body, &env); err != nil {
			return fmt.Errorf("decode solana %s envelope: %w", method, err)
		}
		if env.Error != nil {
			if env.Error.Code == rpcErrSlotSkipped || env.Error.Code == rpcErrSlotSkippedOrMissing {
				return fmt.Errorf("%w: %s", ErrSlotSkipped, env.Error.Message)
			}
			return fmt.Errorf("solana %s rpc error (%d): %s", method, env.Error.Code, env.Error.Message)
		}
		if dst == nil {
			return nil
		}
		if err := json.Unmarshal(env.Result, dst); err != nil {
			return fmt.Errorf("decode solana %s result: %w", method, err)
		}
		return nil
	}
	if lastErr != nil {
		return lastErr
	}
	return errors.New("solana rpc request failed")
}

// waitRateLimit 串行控制最小请求间隔，保护免费或限额 RPC 节点。
// waitRateLimit enforces MinInterval between outbound RPC requests.
func (c *Client) waitRateLimit(ctx context.Context) error {
	if c.opts.MinInterval <= 0 {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.lastReq.IsZero() {
		if wait := c.opts.MinInterval - time.Since(c.lastReq); wait > 0 {
			if err := sleepBackoff(ctx, wait); err != nil {
				return err
			}
		}
	}
	c.lastReq = time.Now()
	return nil
}

// retryDelay 优先使用 HTTP Retry-After 秒数，否则回退指数退避。
// retryDelay respects Retry-After seconds before falling back to exponential backoff.
func (c *Client) retryDelay(retryAfter string, attempt int) time.Duration {
	if raw := strings.TrimSpace(retryAfter); raw != "" {
		if secs, err := strconv.Atoi(raw); err == nil && secs > 0 {
			d := time.Duration(secs) * time.Second
			if d > c.opts.MaxDelay {
				return c.opts.MaxDelay
			}
			return d
		}
	}
	return c.backoffFor(attempt)
}

// backoffFor 计算带上限的指数退避延迟。
// backoffFor computes a capped exponential backoff duration.
func (c *Client) backoffFor(attempt int) time.Duration {
	delay := c.opts.BaseDelay
	for i := 0; i < attempt; i++ {
		if delay >= c.opts.MaxDelay/2 {
			return c.opts.MaxDelay
		}
		delay *= 2
	}
	if delay > c.opts.MaxDelay {
		return c.opts.MaxDelay
	}
	return delay
}

// sleepBackoff 等待退避时间或提前响应上下文取消。
// sleepBackoff waits for d or exits early on ctx cancellation.
func sleepBackoff(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
