package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	coreerrors "github.com/yinfengjiujian/multi-chain-indexer/internal/core/errors"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/ports"
)

// 编译期断言，确保 Client 实现 ChainAdapter 与 FinalizedHeightProvider 接口。
// Compile-time checks ensuring Client satisfies ChainAdapter and FinalizedHeightProvider.
var (
	_ ports.ChainAdapter            = (*Client)(nil)
	_ ports.FinalizedHeightProvider = (*Client)(nil)
)

// ErrEventsAPINotSupported 表示当前波场节点不提供 TronGrid REST /v1/contracts/*/events 接口（如裸 java-tron 节点）。
// ErrEventsAPINotSupported indicates the node does not expose TronGrid's /v1/contracts/*/events endpoint.
var ErrEventsAPINotSupported = errors.New("tron contract events api not supported")

// tronSuspendedRE 匹配 TronGrid 429 JSON 错误体中的 "suspended for 30 s" 冷却秒数。
// tronSuspendedRE matches TronGrid's non-standard JSON cooldown message ("suspended for N s").
var tronSuspendedRE = regexp.MustCompile(`suspended for (\d+)\s*s`)

// Options 配置波场 HTTP 客户端的超时、重试与可选 TronGrid API Key。
// Options configures timeouts, retries, and optional TronGrid API key authentication.
type Options struct {
	// 逻辑网络键名（如 tron-nile / tron-mainnet）。
	// Logical network key (e.g., tron-nile / tron-mainnet).
	Network string
	// 可选 TronGrid API Key（请求头 TRON-PRO-API-KEY，留空则走公开限额）。
	// Optional TronGrid API key passed via TRON-PRO-API-KEY header.
	APIKey string
	// 单次 HTTP 请求超时时间（默认 15s）。
	// Per-request HTTP timeout (default 15s).
	RPCTimeout time.Duration
	// 可重试错误（429 / 5xx / 网络抖动）最大重试次数（默认 3）。
	// Max retries for transient HTTP errors (default 3).
	MaxRetries int
	// 初始退避延迟（默认 500ms）。
	// Initial retry backoff delay (default 500ms).
	BaseDelay time.Duration
	// 最大退避延迟（默认 10s）。
	// Maximum retry backoff delay (default 10s).
	MaxDelay time.Duration
	// 两次请求之间的最小间隔限速（默认 250ms；传负数表示关闭限速）。
	// Minimum delay between outbound requests (default 250ms; negative disables pacing).
	MinInterval time.Duration
	// 可选自定义 HTTP 客户端（单测注入）。
	// Optional custom HTTP client for testing.
	HTTPClient *http.Client
}

// BlockHeader 描述波场区块头原始 JSON 字段。
// BlockHeader models the TRON block header raw JSON payload.
type BlockHeader struct {
	// 原始区块头数据。
	// Inner header fields.
	RawData struct {
		// 区块高度。
		// Block height number.
		Number uint64 `json:"number"`
		// 父区块哈希。
		// Parent block hash.
		ParentHash string `json:"parentHash"`
		// 出块时间戳（毫秒）。
		// Block timestamp in milliseconds.
		Timestamp int64 `json:"timestamp"`
	} `json:"raw_data"`
}

// Block 描述 /wallet/getblockbynum 与 /wallet/getnowblock 返回的完整区块结构。
// Block models a full TRON block returned by /wallet/getblockbynum and /wallet/getnowblock.
type Block struct {
	// 区块哈希（64 位小写 hex，无 0x）。
	// Block hash (64-char hex without 0x).
	BlockID string `json:"blockID"`
	// 区块头信息。
	// Block header wrapper.
	BlockHeader BlockHeader `json:"block_header"`
	// 区块内包含的交易列表。
	// Transactions included in the block.
	Transactions []Transaction `json:"transactions"`
}

// Transaction 描述波场区块内的单笔交易结构。
// Transaction models a single transaction inside a TRON block.
type Transaction struct {
	// 交易哈希（64 位 hex，无 0x）。
	// Transaction ID (64-char hex without 0x).
	TxID string `json:"txID"`
	// 交易执行结果列表（ret[0].contractRet == "SUCCESS" 表示成功）。
	// Execution results; ret[0].contractRet == "SUCCESS" indicates success.
	Ret []struct {
		ContractRet string `json:"contractRet"`
	} `json:"ret"`
	// 交易原始数据与合约调用列表。
	// Raw transaction data and contracts.
	RawData struct {
		Timestamp int64 `json:"timestamp"`
		Contract  []struct {
			Type      string `json:"type"`
			Parameter struct {
				Value struct {
					Amount       int64  `json:"amount"`
					OwnerAddress string `json:"owner_address"`
					ToAddress    string `json:"to_address"`
				} `json:"value"`
			} `json:"parameter"`
		} `json:"contract"`
	} `json:"raw_data"`
}

// TransactionInfo 描述 /wallet/gettransactioninfobyblocknum 返回的单笔交易回执与合约事件日志。
// TransactionInfo models receipt and smart contract event logs returned by /wallet/gettransactioninfobyblocknum.
type TransactionInfo struct {
	// 交易哈希。
	// Transaction ID.
	ID string `json:"id"`
	// 所在区块高度。
	// Block height.
	BlockNumber uint64 `json:"blockNumber"`
	// 出块时间戳（毫秒）。
	// Block timestamp in milliseconds.
	BlockTimeStamp int64 `json:"blockTimeStamp"`
	// 交易回执（result 为空或 SUCCESS 表示执行成功）。
	// Execution receipt (empty or "SUCCESS" means succeeded).
	Receipt struct {
		Result string `json:"result"`
	} `json:"receipt"`
	// 合约事件日志数组（TRC-20 Transfer 位于此处）。
	// Smart contract logs emitted by this transaction.
	Log []EventLog `json:"log"`
}

// EventLog 描述波场单条 TVM 合约事件日志。
// EventLog models a single TVM smart contract event log entry.
type EventLog struct {
	// 发出事件的合约地址（20 字节 hex，无 41 和 0x 前缀）。
	// Emitting contract address (20-byte hex without 41 or 0x prefix).
	Address string `json:"address"`
	// 索引主题列表（32 字节 hex，无 0x 前缀）。
	// Indexed log topics (32-byte hex without 0x prefix).
	Topics []string `json:"topics"`
	// 非索引数据字段（hex，无 0x 前缀）。
	// ABI-encoded non-indexed log data (hex without 0x prefix).
	Data string `json:"data"`
}

// Client 封装波场 TRON 全节点 HTTP JSON-API 调用，提供退避重试与身份强校验。
// Client wraps TRON full-node HTTP JSON-API endpoints with retry backoff and network identity verification.
type Client struct {
	// 节点根 URL（已去除末尾斜杠）。
	// Base node URL without trailing slash.
	baseURL string
	// 客户端配置参数。
	// Client configuration.
	opts Options
	// 底层 HTTP 客户端。
	// Underlying HTTP client.
	httpClient *http.Client
	// 互斥锁保护最小请求间隔时间戳。
	// Mutex guarding rate-limit pacing state.
	mu sync.Mutex
	// 上一次发起 HTTP 请求的时间戳。
	// Timestamp of the previous outbound HTTP request.
	lastReq time.Time
}

// NewClient 创建一个波场 TRON HTTP 客户端。
// NewClient constructs a TRON HTTP API client.
func NewClient(baseURL string, opts Options) (*Client, error) {
	u := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if u == "" {
		return nil, fmt.Errorf("%w: tron rpc url must not be empty", coreerrors.ErrFatalConfig)
	}
	if opts.RPCTimeout <= 0 {
		opts.RPCTimeout = 15 * time.Second
	}
	if opts.MaxRetries < 0 {
		opts.MaxRetries = 0
	}
	if opts.BaseDelay <= 0 {
		opts.BaseDelay = 500 * time.Millisecond
	}
	if opts.MaxDelay <= 0 {
		opts.MaxDelay = 10 * time.Second
	}
	if opts.MinInterval == 0 {
		opts.MinInterval = 250 * time.Millisecond
	}
	hc := opts.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: opts.RPCTimeout}
	}
	return &Client{baseURL: u, opts: opts, httpClient: hc}, nil
}

// ChainType 返回固定家族标识 tron。
// ChainType returns model.ChainTypeTRON.
func (c *Client) ChainType() model.ChainType { return model.ChainTypeTRON }

// Network 返回当前配置的逻辑网络键名。
// Network returns the logical network key.
func (c *Client) Network() string { return c.opts.Network }

// Close 为 HTTP 客户端释放空闲连接。
// Close releases idle HTTP connections.
func (c *Client) Close() error {
	c.httpClient.CloseIdleConnections()
	return nil
}

// NetworkIdentity 读取波场创世块（高度 0）并返回网络身份（NativeChainID 取创世哈希末 8 位，避免与主网/测试网混淆）。
// NetworkIdentity queries genesis block 0 and returns TRON's network identity for anti-mixup validation.
func (c *Client) NetworkIdentity(ctx context.Context) (model.NetworkIdentity, error) {
	gen, err := c.GetBlockByNum(ctx, 0)
	if err != nil {
		return model.NetworkIdentity{}, err
	}
	genHash := strings.ToLower(strings.TrimSpace(gen.BlockID))
	if genHash == "" {
		return model.NetworkIdentity{}, fmt.Errorf("%w: empty tron genesis blockID", coreerrors.ErrRetryable)
	}
	chainID := "0x" + genHash
	if len(genHash) >= 8 {
		chainID = "0x" + genHash[len(genHash)-8:]
	}
	return model.NetworkIdentity{
		ChainType:     model.ChainTypeTRON,
		Network:       c.opts.Network,
		NativeChainID: chainID,
		GenesisHash:   genHash,
	}, nil
}

// LatestHeight 查询 /wallet/getnowblock 获取最新区块高度。
// LatestHeight returns the latest block height from /wallet/getnowblock.
func (c *Client) LatestHeight(ctx context.Context) (uint64, error) {
	var blk Block
	if err := c.postJSON(ctx, "/wallet/getnowblock", map[string]any{}, &blk); err != nil {
		return 0, err
	}
	if blk.BlockID == "" {
		return 0, fmt.Errorf("%w: empty response from getnowblock", coreerrors.ErrRetryable)
	}
	return blk.BlockHeader.RawData.Number, nil
}

// FinalizedHeight 查询 /walletsolidity/getnowblock 获取已固化（不可逆）区块高度。
// FinalizedHeight returns the solidified (irreversible) block height from /walletsolidity/getnowblock.
func (c *Client) FinalizedHeight(ctx context.Context) (uint64, error) {
	var blk Block
	if err := c.postJSON(ctx, "/walletsolidity/getnowblock", map[string]any{}, &blk); err != nil {
		return 0, err
	}
	if blk.BlockID == "" {
		return 0, fmt.Errorf("%w: empty response from walletsolidity/getnowblock", coreerrors.ErrRetryable)
	}
	return blk.BlockHeader.RawData.Number, nil
}

// GetBlockByNum 按高度拉取单个完整区块及交易列表。
// GetBlockByNum fetches a full TRON block and its transactions by height.
func (c *Client) GetBlockByNum(ctx context.Context, num uint64) (Block, error) {
	var blk Block
	if err := c.postJSON(ctx, "/wallet/getblockbynum", map[string]uint64{"num": num}, &blk); err != nil {
		return Block{}, err
	}
	if blk.BlockID == "" {
		return Block{}, fmt.Errorf("%w: block %d not found", coreerrors.ErrRetryable, num)
	}
	return blk, nil
}

// GetTransactionInfoByBlockNum 按高度拉取区块内全部交易回执与 TVM 合约事件日志。
// GetTransactionInfoByBlockNum fetches receipts and event logs for all transactions in the given block.
func (c *Client) GetTransactionInfoByBlockNum(ctx context.Context, num uint64) ([]TransactionInfo, error) {
	var infos []TransactionInfo
	if err := c.postJSON(ctx, "/wallet/gettransactioninfobyblocknum", map[string]uint64{"num": num}, &infos); err != nil {
		return nil, err
	}
	return infos, nil
}

// GetTransactionInfoByID 按交易哈希查询单笔交易回执与所在区块高度（供 TronGrid TRC-20 回填补齐高度）。
// GetTransactionInfoByID fetches receipt metadata including blockNumber for a single transaction ID.
func (c *Client) GetTransactionInfoByID(ctx context.Context, txID string) (TransactionInfo, error) {
	var info TransactionInfo
	if err := c.postJSON(ctx, "/wallet/gettransactioninfobyid", map[string]string{"value": strings.TrimSpace(txID)}, &info); err != nil {
		return TransactionInfo{}, err
	}
	return info, nil
}

// BatchHeaders 实现按高度区间拉取区块头摘要（供回填时间二分复用）。
// BatchHeaders fetches TRON block header summaries over [fromHeight, toHeight].
func (c *Client) BatchHeaders(ctx context.Context, fromHeight, toHeight uint64) ([]model.RawBlock, error) {
	if fromHeight > toHeight {
		return nil, nil
	}
	out := make([]model.RawBlock, 0, toHeight-fromHeight+1)
	for h := fromHeight; h <= toHeight; h++ {
		blk, err := c.GetBlockByNum(ctx, h)
		if err != nil {
			return nil, err
		}
		out = append(out, BlockToRawBlock(0, blk, model.FinalityConfirmed))
	}
	return out, nil
}

// BlockToRawBlock 将波场区块转换为跨链统一 RawBlock（时间戳由毫秒转为秒）。
// BlockToRawBlock converts a TRON Block into model.RawBlock with timestamp converted to seconds.
func BlockToRawBlock(chainNetworkID uint64, blk Block, finality model.FinalityStatus) model.RawBlock {
	var ts uint64
	if blk.BlockHeader.RawData.Timestamp > 0 {
		ts = uint64(blk.BlockHeader.RawData.Timestamp / 1000)
	}
	return model.RawBlock{
		ChainNetworkID: chainNetworkID,
		ChainType:      model.ChainTypeTRON,
		Height:         blk.BlockHeader.RawData.Number,
		Hash:           strings.ToLower(strings.TrimSpace(blk.BlockID)),
		ParentHash:     strings.ToLower(strings.TrimSpace(blk.BlockHeader.RawData.ParentHash)),
		Timestamp:      ts,
		Finality:       finality,
	}
}

// ContractEvent 描述 TronGrid GET /v1/contracts/{addr}/events 返回的单条 Transfer 事件。
// ContractEvent models a single Transfer event returned by TronGrid's contract events API.
type ContractEvent struct {
	// 所在区块高度。
	// Block number.
	BlockNumber uint64 `json:"block_number"`
	// 出块时间戳（毫秒）。
	// Block timestamp in milliseconds.
	BlockTimestamp int64 `json:"block_timestamp"`
	// 发出事件的合约地址（Base58 T...）。
	// Contract address emitting the event.
	ContractAddress string `json:"contract_address"`
	// 交易内事件序号。
	// Event index within the transaction.
	EventIndex int `json:"event_index"`
	// 事件名（如 Transfer）。
	// Event name (e.g., Transfer).
	EventName string `json:"event_name"`
	// 交易哈希（64 位 hex，无 0x）。
	// Transaction hash without 0x prefix.
	TransactionID string `json:"transaction_id"`
	// 事件解码参数（from / to / value）。
	// Decoded event fields (from, to, value).
	Result map[string]any `json:"result"`
}

// contractEventsResponse 描述 TronGrid 合约事件分页响应外壳。
// contractEventsResponse wraps paginated results from /v1/contracts/{addr}/events.
type contractEventsResponse struct {
	Data []ContractEvent `json:"data"`
	Meta struct {
		Fingerprint string `json:"fingerprint"`
	} `json:"meta"`
}

// GetContractTransferEvents 按指定合约与区块高度分页拉取 TRC-20 Transfer 事件（通用支持任意 TRC-20 合约，省流量）。
// GetContractTransferEvents fetches paginated Transfer events for any TRC-20 contract at blockNumber.
func (c *Client) GetContractTransferEvents(ctx context.Context, contractB58 string, blockNumber uint64) ([]ContractEvent, error) {
	var all []ContractEvent
	fingerprint := ""
	for {
		path := fmt.Sprintf("/v1/contracts/%s/events?event_name=Transfer&block_number=%d&limit=200",
			strings.TrimSpace(contractB58), blockNumber)
		if fingerprint != "" {
			path += "&fingerprint=" + fingerprint
		}
		var page contractEventsResponse
		if err := c.getJSON(ctx, path, &page); err != nil {
			return nil, err
		}
		all = append(all, page.Data...)
		if strings.TrimSpace(page.Meta.Fingerprint) == "" || len(page.Data) == 0 {
			break
		}
		fingerprint = strings.TrimSpace(page.Meta.Fingerprint)
	}
	return all, nil
}

// getJSON 发送带限速、可选 API Key 和 429 冷却退避的 JSON GET 请求（供 TronGrid REST 接口使用）。
// getJSON executes a rate-limited, retried GET request with optional TronGrid API key authentication.
func (c *Client) getJSON(ctx context.Context, path string, dst any) error {
	url := c.baseURL + path
	var lastErr error
	for attempt := 0; attempt <= c.opts.MaxRetries; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := c.waitRateLimit(ctx); err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return err
		}
		req.Header.Set("Accept", "application/json")
		if c.opts.APIKey != "" {
			req.Header.Set("TRON-PRO-API-KEY", c.opts.APIKey)
		}
		resp, err := c.httpClient.Do(req)
		if err != nil {
			lastErr = fmt.Errorf("%w: tron get %s: %v", coreerrors.ErrRetryable, path, err)
			if attempt < c.opts.MaxRetries {
				if sleepErr := sleepBackoff(ctx, c.backoffFor(attempt)); sleepErr != nil {
					return sleepErr
				}
				continue
			}
			return lastErr
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
		_ = resp.Body.Close()
		if readErr != nil {
			lastErr = fmt.Errorf("%w: read tron get %s: %v", coreerrors.ErrRetryable, path, readErr)
			if attempt < c.opts.MaxRetries {
				if sleepErr := sleepBackoff(ctx, c.backoffFor(attempt)); sleepErr != nil {
					return sleepErr
				}
				continue
			}
			return lastErr
		}
		if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed || resp.StatusCode == http.StatusNotImplemented {
			return fmt.Errorf("%w: tron %s returned HTTP %d", ErrEventsAPINotSupported, path, resp.StatusCode)
		}
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
			lastErr = fmt.Errorf("%w: tron %s returned HTTP %d", coreerrors.ErrRetryable, path, resp.StatusCode)
			if attempt < c.opts.MaxRetries {
				delay := c.retryDelay(resp.Header.Get("Retry-After"), body, attempt)
				if sleepErr := sleepBackoff(ctx, delay); sleepErr != nil {
					return sleepErr
				}
				continue
			}
			return lastErr
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return fmt.Errorf("tron %s returned HTTP %d: %s", path, resp.StatusCode, strings.TrimSpace(string(body)))
		}
		if err := json.Unmarshal(body, dst); err != nil {
			return fmt.Errorf("decode tron %s response: %w", path, err)
		}
		return nil
	}
	if lastErr != nil {
		return lastErr
	}
	return errors.New("tron get request failed")
}

// postJSON 发送带可选 API Key 和指数退避重试的 JSON POST 请求。
// postJSON executes a JSON POST request with optional TronGrid API key and exponential backoff retries.
func (c *Client) postJSON(ctx context.Context, path string, reqBody any, dst any) error {
	payload, err := json.Marshal(reqBody)
	if err != nil {
		return err
	}
	url := c.baseURL + path
	var lastErr error
	for attempt := 0; attempt <= c.opts.MaxRetries; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := c.waitRateLimit(ctx); err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		if c.opts.APIKey != "" {
			req.Header.Set("TRON-PRO-API-KEY", c.opts.APIKey)
		}

		resp, err := c.httpClient.Do(req)
		if err != nil {
			lastErr = fmt.Errorf("%w: tron post %s: %v", coreerrors.ErrRetryable, path, err)
			if attempt < c.opts.MaxRetries {
				if sleepErr := sleepBackoff(ctx, c.backoffFor(attempt)); sleepErr != nil {
					return sleepErr
				}
				continue
			}
			return lastErr
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
		_ = resp.Body.Close()
		if readErr != nil {
			lastErr = fmt.Errorf("%w: read tron response %s: %v", coreerrors.ErrRetryable, path, readErr)
			if attempt < c.opts.MaxRetries {
				if sleepErr := sleepBackoff(ctx, c.backoffFor(attempt)); sleepErr != nil {
					return sleepErr
				}
				continue
			}
			return lastErr
		}

		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
			lastErr = fmt.Errorf("%w: tron %s returned HTTP %d", coreerrors.ErrRetryable, path, resp.StatusCode)
			if attempt < c.opts.MaxRetries {
				delay := c.retryDelay(resp.Header.Get("Retry-After"), body, attempt)
				if sleepErr := sleepBackoff(ctx, delay); sleepErr != nil {
					return sleepErr
				}
				continue
			}
			return lastErr
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return fmt.Errorf("tron %s returned HTTP %d: %s", path, resp.StatusCode, strings.TrimSpace(string(body)))
		}
		if err := json.Unmarshal(body, dst); err != nil {
			return fmt.Errorf("decode tron %s response: %w", path, err)
		}
		return nil
	}
	if lastErr != nil {
		return lastErr
	}
	return errors.New("tron request failed")
}

// waitRateLimit 串行控制两次请求之间的最小间隔，降低主网追块触发 429 的概率。
// waitRateLimit paces outbound requests to respect MinInterval.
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

// retryDelay 优先解析 HTTP Retry-After（整数秒），其次识别 TronGrid 响应体中的 "suspended for N s"，最后回退指数退避。
// retryDelay prefers Retry-After header, then TronGrid's "suspended for N s" body hint, then capped exponential backoff.
func (c *Client) retryDelay(retryAfter string, body []byte, attempt int) time.Duration {
	if raw := strings.TrimSpace(retryAfter); raw != "" {
		if secs, err := strconv.Atoi(raw); err == nil && secs > 0 {
			d := time.Duration(secs) * time.Second
			if d > c.opts.MaxDelay {
				return c.opts.MaxDelay
			}
			return d
		}
	}
	if m := tronSuspendedRE.FindSubmatch(body); len(m) == 2 {
		if secs, err := strconv.Atoi(string(m[1])); err == nil && secs > 0 {
			d := time.Duration(secs+1) * time.Second
			// TronGrid 冷却提示最多封顶 35s，确保等完后一次重试成功。
			// Cap TronGrid's explicit suspension wait at 35s so the retry clears the cooldown.
			if d > 35*time.Second {
				return 35 * time.Second
			}
			return d
		}
	}
	return c.backoffFor(attempt)
}

// backoffFor 按尝试序号计算带上限的指数退避时长。
// backoffFor computes capped exponential backoff duration for the given retry attempt.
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

// sleepBackoff 等待指定退避时间或提前响应上下文取消。
// sleepBackoff waits for d or returns early if ctx is canceled.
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
