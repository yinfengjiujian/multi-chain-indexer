package alchemy

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
)

// Options 配置 Alchemy 历史转账客户端的超时、限速间隔与重试次数。
// Options configures HTTP timeout, rate-limit pacing, and retry attempts for Alchemy history queries.
type Options struct {
	// 单次 HTTP 请求超时时间（默认 15s）。
	// HTTP request timeout.
	Timeout time.Duration
	// 两次连续请求之间的最小间隔（默认 650ms ≈ 1.5 req/s，避开免费版 300 CU/s 限流）。
	// Minimum delay between requests (default 650ms to stay safely under 300 CU/s free tier).
	MinInterval time.Duration
	// 可重试错误（429 / 5xx）最大重试次数。
	// Max retry attempts for HTTP 429 or 5xx.
	MaxRetries int
	// 可选自定义 HTTP 客户端（单测可注入 Mock）。
	// Optional custom HTTP client.
	HTTPClient *http.Client
}

// TransferQuery 描述单次 alchemy_getAssetTransfers 分页查询条件。
// TransferQuery defines parameters for a single alchemy_getAssetTransfers page call.
type TransferQuery struct {
	// 起始区块高度（0 表示创世块 0x0）。
	// Start block height (0 encodes "0x0").
	FromBlock uint64
	// 结束区块高度（0 表示 latest）。
	// End block height (0 encodes "latest").
	ToBlock uint64
	// 按发送方过滤（与 ToAddress 二选一）。
	// Optional sender address filter.
	FromAddress string
	// 按接收方过滤（与 FromAddress 二选一）。
	// Optional recipient address filter.
	ToAddress string
	// 资产类别列表（external / internal / erc20 / erc721 / erc1155）。
	// Asset categories requested.
	Categories []string
	// 单页最大返回条数（Alchemy 上限 1000）。
	// Max entries per page (up to 1000).
	MaxCount int
	// 上一页返回的翻页游标。
	// Pagination cursor returned by the previous page.
	PageKey string
}

// TransferItem 描述 Alchemy 返回的单条标准化历史转账记录。
// TransferItem represents one transfer returned by alchemy_getAssetTransfers.
type TransferItem struct {
	// 所在区块高度。
	// Block height.
	BlockHeight uint64
	// 交易哈希（小写 0x...）。
	// Transaction hash.
	TxHash string
	// 唯一事件定位键（来自 Alchemy uniqueId，保证幂等防重）。
	// Deterministic unique ID for idempotent storage.
	UniqueID string
	// 转出方地址（小写）。
	// Sender address.
	From string
	// 接收方地址（小写）。
	// Recipient address.
	To string
	// 资产类别（external / internal / erc20 / erc721）。
	// Alchemy transfer category.
	Category string
	// 代币合约地址（原生 ETH 填 "NATIVE"）。
	// Contract address or "NATIVE".
	TokenAddress string
	// 代币符号（Alchemy 附带，如 USDC / ETH）。
	// Optional token symbol reported by Alchemy.
	Symbol string
	// 小数位数（从 rawContract.decimal 十六进制解析）。
	// Token decimals parsed from rawContract.decimal.
	Decimals int
	// 最小单位精确大整数金额（优先读 rawContract.value 防浮点丢精度）。
	// Exact base-unit amount (*big.Int).
	Amount *big.Int
	// 出块时间戳（Unix 秒，取自 withMetadata.blockTimestamp）。
	// Block timestamp in Unix seconds.
	Timestamp uint64
}

// PageResult 封装单页查询结果与可选下一页游标。
// PageResult holds one page of transfers and the optional continuation pageKey.
type PageResult struct {
	// 当前页转账列表。
	// Transfers returned in this page.
	Transfers []TransferItem
	// 下一页游标（为空表示已翻完）。
	// Next page cursor (empty when exhausted).
	PageKey string
}

// Client 通过零额外依赖 HTTP 调用 Alchemy alchemy_getAssetTransfers 接口。
// Client calls Alchemy's alchemy_getAssetTransfers JSON-RPC API with pacing and retries.
type Client struct {
	// Alchemy RPC URL（含 API Key，严禁打印到日志）。
	// Alchemy RPC endpoint URL (never logged).
	rpcURL string
	// 复用的 HTTP 客户端。
	// Shared HTTP client.
	httpClient *http.Client
	// 限速与重试参数。
	// Pacing and retry configuration.
	opts Options

	// 互斥锁 + 上次请求时间，用于简单精准的请求间隔限速。
	// Mutex and last request time for pacing.
	mu      sync.Mutex
	lastReq time.Time
}

// NewClient 创建 Alchemy 历史转账客户端实例。
// NewClient constructs a new rate-limited Alchemy history API client.
func NewClient(rpcURL string, opts Options) *Client {
	if opts.Timeout <= 0 {
		opts.Timeout = 15 * time.Second
	}
	if opts.MinInterval <= 0 {
		opts.MinInterval = 650 * time.Millisecond
	}
	if opts.MaxRetries < 0 {
		opts.MaxRetries = 0
	}
	if opts.MaxRetries == 0 {
		opts.MaxRetries = 3
	}
	hc := opts.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: opts.Timeout}
	}
	return &Client{
		rpcURL:     strings.TrimSpace(rpcURL),
		httpClient: hc,
		opts:       opts,
	}
}

// GetAssetTransfers 调用 alchemy_getAssetTransfers 并解析精确大整数金额、代币符号与小数位。
// GetAssetTransfers fetches a single page of historical asset transfers from Alchemy.
func (c *Client) GetAssetTransfers(ctx context.Context, q TransferQuery) (PageResult, error) {
	if c.rpcURL == "" {
		return PageResult{}, fmt.Errorf("alchemy rpc url is empty")
	}
	fromHex := fmt.Sprintf("0x%x", q.FromBlock)
	toHex := "latest"
	if q.ToBlock > 0 {
		toHex = fmt.Sprintf("0x%x", q.ToBlock)
	}
	cats := q.Categories
	if len(cats) == 0 {
		cats = []string{"external", "internal", "erc20", "erc721"}
	}
	maxCount := q.MaxCount
	if maxCount <= 0 || maxCount > 1000 {
		maxCount = 1000
	}

	paramsObj := map[string]any{
		"fromBlock":        fromHex,
		"toBlock":          toHex,
		"category":         cats,
		"withMetadata":     true,
		"excludeZeroValue": true,
		"maxCount":         fmt.Sprintf("0x%x", maxCount),
	}
	if q.FromAddress != "" {
		paramsObj["fromAddress"] = q.FromAddress
	}
	if q.ToAddress != "" {
		paramsObj["toAddress"] = q.ToAddress
	}
	if q.PageKey != "" {
		paramsObj["pageKey"] = q.PageKey
	}

	body, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "alchemy_getAssetTransfers",
		"params":  []any{paramsObj},
	})
	if err != nil {
		return PageResult{}, err
	}

	raw, err := c.postWithRetry(ctx, body)
	if err != nil {
		return PageResult{}, err
	}

	return parseAssetTransfersResponse(raw)
}

// postWithRetry 执行请求间隔限速并在 HTTP 429 / 5xx 时按退避重试（错误信息绝不回显 RPC URL）。
// postWithRetry applies pacing and backoff retries on 429/5xx without ever echoing the RPC URL.
func (c *Client) postWithRetry(ctx context.Context, body []byte) ([]byte, error) {
	delay := 500 * time.Millisecond
	var lastErr error
	for attempt := 0; attempt <= c.opts.MaxRetries; attempt++ {
		if err := c.waitTurn(ctx); err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.rpcURL, bytes.NewReader(body))
		if err != nil {
			return nil, fmt.Errorf("build alchemy request: %w", err)
		}
		req.Header.Set("Content-Type", "application/json")

		resp, err := c.httpClient.Do(req)
		if err != nil {
			lastErr = fmt.Errorf("alchemy transport error")
		} else {
			var buf bytes.Buffer
			_, readErr := buf.ReadFrom(resp.Body)
			_ = resp.Body.Close()
			if readErr != nil {
				lastErr = fmt.Errorf("read alchemy response: %w", readErr)
			} else if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				return buf.Bytes(), nil
			} else if resp.StatusCode != http.StatusTooManyRequests && resp.StatusCode < 500 {
				return nil, fmt.Errorf("alchemy http %d", resp.StatusCode)
			} else {
				lastErr = fmt.Errorf("alchemy retryable http %d", resp.StatusCode)
			}
		}

		if attempt == c.opts.MaxRetries {
			break
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
		delay *= 2
		if delay > 10*time.Second {
			delay = 10 * time.Second
		}
	}
	return nil, lastErr
}

// waitTurn 控制相邻两次 Alchemy 请求的最小间隔，平滑避开 CUPS 限流。
// waitTurn paces outbound requests to respect MinInterval.
func (c *Client) waitTurn(ctx context.Context) error {
	c.mu.Lock()
	now := time.Now()
	wait := c.opts.MinInterval - now.Sub(c.lastReq)
	if wait > 0 {
		c.lastReq = now.Add(wait)
	} else {
		c.lastReq = now
	}
	c.mu.Unlock()
	if wait <= 0 {
		return nil
	}
	timer := time.NewTimer(wait)
	select {
	case <-ctx.Done():
		timer.Stop()
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// parseAssetTransfersResponse 反序列化 Alchemy 返回并还原精确大整数金额。
// parseAssetTransfersResponse decodes the JSON-RPC payload into normalized TransferItems.
func parseAssetTransfersResponse(raw []byte) (PageResult, error) {
	var rpcResp struct {
		Result struct {
			PageKey   string `json:"pageKey"`
			Transfers []struct {
				BlockNum    string   `json:"blockNum"`
				UniqueID    string   `json:"uniqueId"`
				Hash        string   `json:"hash"`
				From        string   `json:"from"`
				To          string   `json:"to"`
				Asset       string   `json:"asset"`
				Category    string   `json:"category"`
				TokenID     string   `json:"tokenId"`
				Value       *float64 `json:"value"`
				RawContract struct {
					Value   string `json:"value"`
					Address string `json:"address"`
					Decimal string `json:"decimal"`
				} `json:"rawContract"`
				Metadata struct {
					BlockTimestamp string `json:"blockTimestamp"`
				} `json:"metadata"`
			} `json:"transfers"`
		} `json:"result"`
		Error *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &rpcResp); err != nil {
		return PageResult{}, fmt.Errorf("decode alchemy response: %w", err)
	}
	if rpcResp.Error != nil {
		return PageResult{}, fmt.Errorf("alchemy rpc error %d: %s", rpcResp.Error.Code, rpcResp.Error.Message)
	}

	items := make([]TransferItem, 0, len(rpcResp.Result.Transfers))
	for _, tr := range rpcResp.Result.Transfers {
		height := parseHexUint64(tr.BlockNum)
		decimals := int(parseHexUint64(tr.RawContract.Decimal))
		cat := strings.ToLower(strings.TrimSpace(tr.Category))

		tokenAddr := strings.ToLower(strings.TrimSpace(tr.RawContract.Address))
		if tokenAddr == "" && (cat == "external" || cat == "internal") {
			tokenAddr = model.NativeTokenAddress
			decimals = 18
		}
		if tokenAddr == "" {
			continue
		}

		amount := big.NewInt(0)
		if cat == "erc721" {
			amount = big.NewInt(1)
		} else if tr.RawContract.Value != "" && tr.RawContract.Value != "0x" {
			if parsed, ok := new(big.Int).SetString(strings.TrimPrefix(tr.RawContract.Value, "0x"), 16); ok {
				amount = parsed
			}
		}

		var ts uint64
		if tr.Metadata.BlockTimestamp != "" {
			if t, err := time.Parse(time.RFC3339, tr.Metadata.BlockTimestamp); err == nil {
				ts = uint64(t.Unix())
			}
		}

		eventIdx := canonicalEventIndex(cat, tr.UniqueID)

		items = append(items, TransferItem{
			BlockHeight:  height,
			TxHash:       strings.ToLower(strings.TrimSpace(tr.Hash)),
			UniqueID:     eventIdx,
			From:         strings.ToLower(strings.TrimSpace(tr.From)),
			To:           strings.ToLower(strings.TrimSpace(tr.To)),
			Category:     cat,
			TokenAddress: tokenAddr,
			Symbol:       strings.TrimSpace(tr.Asset),
			Decimals:     decimals,
			Amount:       amount,
			Timestamp:    ts,
		})
	}
	return PageResult{
		Transfers: items,
		PageKey:   strings.TrimSpace(rpcResp.Result.PageKey),
	}, nil
}

// canonicalEventIndex 将 Alchemy uniqueId 归一化为与实时 RPC 扫描一致的 event_index，实现自动去重。
// canonicalEventIndex maps Alchemy uniqueId to the same event_index format used by live RPC scanning.
func canonicalEventIndex(category, uniqueID string) string {
	// 外层原生 ETH 转账与 native_transfer@v1 统一使用 "tx"。
	// Outer native ETH sends share "tx" with native_transfer@v1.
	if category == "external" {
		return "tx"
	}
	uid := strings.TrimSpace(uniqueID)
	// 标准日志类（erc20 / erc721）的 uniqueId 形如 "0x...:log:3"，提取真实十进制 logIndex。
	// Extract the decimal logIndex from Alchemy log uniqueIds (e.g., "0x...:log:3").
	if idx := strings.LastIndex(uid, ":log:"); idx >= 0 {
		logIdx := strings.TrimSpace(uid[idx+len(":log:"):])
		if logIdx != "" {
			return logIdx
		}
	}
	// internal 内部转账等无标准日志序号的记录保留 alc: 前缀，由存储层按业务五元组兜底去重。
	// Keep the alc: prefix for non-log items (e.g., internal transfers); store falls back to tuple dedup.
	if uid == "" {
		return "alc:" + category
	}
	return "alc:" + uid
}

// parseHexUint64 解析可选的 0x 十六进制无符号整数，失败时返回 0。
// parseHexUint64 parses a 0x-prefixed hex uint64 string, returning 0 if empty or invalid.
func parseHexUint64(raw string) uint64 {
	s := strings.TrimPrefix(strings.TrimSpace(raw), "0x")
	s = strings.TrimPrefix(s, "0X")
	if s == "" {
		return 0
	}
	val, ok := new(big.Int).SetString(s, 16)
	if !ok || !val.IsUint64() {
		return 0
	}
	return val.Uint64()
}
