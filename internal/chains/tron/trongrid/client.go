package trongrid

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	tronaddr "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/tron/address"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/engine/backfill"
)

// 编译期断言，确保 Client 实现 backfill.HistoryProvider 接口。
// Compile-time check ensuring Client satisfies backfill.HistoryProvider.
var _ backfill.HistoryProvider = (*Client)(nil)

// Options 配置 TronGrid 历史回填客户端的超时、限速间隔与可选 API Key。
// Options configures timeouts, rate limiting, and optional TronGrid API key authentication.
type Options struct {
	// 可选 TronGrid API Key（请求头 TRON-PRO-API-KEY）。
	// Optional TronGrid API key sent as TRON-PRO-API-KEY.
	APIKey string
	// 单次请求超时时间（默认 20s）。
	// Per-request timeout (default 20s).
	Timeout time.Duration
	// 最小请求间隔（默认 600ms，防免费额度 429）。
	// Minimum delay between requests (default 600ms).
	MinInterval time.Duration
	// 可重试错误最大重试次数（默认 3）。
	// Max retries for transient HTTP errors (default 3).
	MaxRetries int
	// 可选自定义 HTTP 客户端（单测注入）。
	// Optional HTTP client for unit tests.
	HTTPClient *http.Client
	// 可选交易高度解析函数（用于补齐 TronGrid TRC-20 列表缺失的 blockNumber）。
	// Optional resolver returning blockNumber for a transaction ID missing from TRC-20 history payloads.
	BlockHeightResolver func(ctx context.Context, txID string) (uint64, error)
}

// trc20Response 描述 TronGrid /v1/accounts/{addr}/transactions/trc20 的分页响应。
// trc20Response models TronGrid's TRC-20 account transaction history response.
type trc20Response struct {
	Data []struct {
		TransactionID  string `json:"transaction_id"`
		BlockTimestamp int64  `json:"block_timestamp"`
		From           string `json:"from"`
		To             string `json:"to"`
		Value          string `json:"value"`
		Type           string `json:"type"`
		TokenInfo      struct {
			Symbol   string `json:"symbol"`
			Address  string `json:"address"`
			Decimals int    `json:"decimals"`
		} `json:"token_info"`
	} `json:"data"`
	Meta struct {
		Fingerprint string `json:"fingerprint"`
	} `json:"meta"`
}

// trxResponse 描述 TronGrid /v1/accounts/{addr}/transactions 的原生 TRX 分页响应。
// trxResponse models TronGrid's native TRX account transaction history response.
type trxResponse struct {
	Data []struct {
		TxID           string `json:"txID"`
		BlockNumber    uint64 `json:"blockNumber"`
		BlockTimestamp int64  `json:"block_timestamp"`
		Ret            []struct {
			ContractRet string `json:"contractRet"`
		} `json:"ret"`
		RawData struct {
			Contract []struct {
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
	} `json:"data"`
	Meta struct {
		Fingerprint string `json:"fingerprint"`
	} `json:"meta"`
}

// Client 对接 TronGrid REST v1 历史接口，作为可插拔的 HistoryProvider 插件注册到回填引擎。
// Client implements backfill.HistoryProvider against TronGrid REST v1 account history endpoints.
type Client struct {
	// TronGrid 根 URL（如 https://nile.trongrid.io 或 https://api.trongrid.io）。
	// Base TronGrid URL without trailing slash.
	baseURL string
	// 客户端配置参数。
	// Client options.
	opts Options
	// 底层 HTTP 客户端。
	// Underlying HTTP client.
	httpClient *http.Client
	// 互斥锁保护最小请求间隔限速时间戳。
	// Mutex guarding rate-limit pacing state.
	mu sync.Mutex
	// 上次发起请求的时间戳。
	// Timestamp of the previous HTTP request.
	lastReq time.Time
}

// NewClient 创建一个限速的 TronGrid 历史回填客户端。
// NewClient constructs a rate-limited TronGrid history provider client.
func NewClient(baseURL string, opts Options) *Client {
	if opts.Timeout <= 0 {
		opts.Timeout = 20 * time.Second
	}
	if opts.MinInterval <= 0 {
		opts.MinInterval = 600 * time.Millisecond
	}
	if opts.MaxRetries < 0 {
		opts.MaxRetries = 0
	}
	hc := opts.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: opts.Timeout}
	}
	return &Client{
		baseURL:    strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		opts:       opts,
		httpClient: hc,
	}
}

// Name 返回插件名称 "trongrid"。
// Name returns the provider key "trongrid".
func (c *Client) Name() string { return "trongrid" }

// ChainType 返回固定家族标识 tron。
// ChainType returns model.ChainTypeTRON.
func (c *Client) ChainType() model.ChainType { return model.ChainTypeTRON }

// FetchTransfers 按地址与方向拉取一页 TRC-20 或原生 TRX 历史转账（支持 fingerprint 断点续拉）。
// FetchTransfers fetches one paginated slice of TRC-20 or native TRX history for an address and direction.
func (c *Client) FetchTransfers(ctx context.Context, q backfill.HistoryQuery) (backfill.HistoryPage, error) {
	addr := strings.TrimSpace(q.FromAddr)
	onlyParam := "only_from"
	if addr == "" {
		addr = strings.TrimSpace(q.ToAddr)
		onlyParam = "only_to"
	}
	if addr == "" {
		return backfill.HistoryPage{}, fmt.Errorf("trongrid requires fromAddr or toAddr")
	}

	wantTRX, wantTRC20 := parseCategories(q.Categories)
	// 用 pageKey 前缀区分当前处于 trc20 阶段还是 trx 阶段，实现单游标串联两类接口。
	// Encode active phase in pageKey ("trc20:" / "trx:") to paginate both endpoints via one cursor.
	phase, fp := decodePhaseCursor(q.PageKey, wantTRC20, wantTRX)
	if phase == "" {
		return backfill.HistoryPage{}, nil
	}

	if phase == "trc20" {
		page, nextFP, err := c.fetchTRC20Page(ctx, addr, onlyParam, fp)
		if err != nil {
			return backfill.HistoryPage{}, err
		}
		nextKey := ""
		if nextFP != "" {
			nextKey = "trc20:" + nextFP
		} else if wantTRX {
			nextKey = "trx:"
		}
		return backfill.HistoryPage{Transfers: page, PageKey: nextKey}, nil
	}

	page, nextFP, err := c.fetchTRXPage(ctx, addr, onlyParam, fp)
	if err != nil {
		return backfill.HistoryPage{}, err
	}
	nextKey := ""
	if nextFP != "" {
		nextKey = "trx:" + nextFP
	}
	return backfill.HistoryPage{Transfers: page, PageKey: nextKey}, nil
}

// fetchTRC20Page 调用 /v1/accounts/{addr}/transactions/trc20 获取一页 TRC-20 历史转账。
// fetchTRC20Page queries TronGrid's TRC-20 history endpoint for one page.
func (c *Client) fetchTRC20Page(ctx context.Context, addr, onlyParam, fingerprint string) ([]backfill.HistoryTransfer, string, error) {
	params := url.Values{}
	params.Set("limit", "100")
	params.Set(onlyParam, "true")
	params.Set("only_confirmed", "true")
	if fingerprint != "" {
		params.Set("fingerprint", fingerprint)
	}
	endpoint := fmt.Sprintf("%s/v1/accounts/%s/transactions/trc20?%s", c.baseURL, url.PathEscape(addr), params.Encode())
	var resp trc20Response
	if err := c.getJSON(ctx, endpoint, &resp); err != nil {
		return nil, "", err
	}
	out := make([]backfill.HistoryTransfer, 0, len(resp.Data))
	heightCache := make(map[string]uint64, len(resp.Data))
	for i, item := range resp.Data {
		if strings.ToLower(item.Type) != "transfer" && item.Type != "" {
			continue
		}
		txHash := strings.ToLower(strings.TrimSpace(item.TransactionID))
		blockHeight := heightCache[txHash]
		if blockHeight == 0 && c.opts.BlockHeightResolver != nil {
			h, err := c.opts.BlockHeightResolver(ctx, txHash)
			if err != nil {
				return nil, "", fmt.Errorf("resolve block height for tron tx %s: %w", txHash, err)
			}
			blockHeight = h
			heightCache[txHash] = h
		}
		out = append(out, backfill.HistoryTransfer{
			BlockHeight:  blockHeight,
			TxHash:       txHash,
			EventIndex:   fmt.Sprintf("alc:trc20:%d", i),
			From:         tronaddr.Normalize(item.From),
			To:           tronaddr.Normalize(item.To),
			Category:     "trc20",
			TokenAddress: tronaddr.Normalize(item.TokenInfo.Address),
			Symbol:       item.TokenInfo.Symbol,
			Decimals:     item.TokenInfo.Decimals,
			AmountRaw:    strings.TrimSpace(item.Value),
			Timestamp:    uint64(item.BlockTimestamp / 1000),
		})
	}
	return out, resp.Meta.Fingerprint, nil
}

// fetchTRXPage 调用 /v1/accounts/{addr}/transactions 获取一页原生 TRX 历史转账。
// fetchTRXPage queries TronGrid's native TRX history endpoint for one page.
func (c *Client) fetchTRXPage(ctx context.Context, addr, onlyParam, fingerprint string) ([]backfill.HistoryTransfer, string, error) {
	params := url.Values{}
	params.Set("limit", "100")
	params.Set(onlyParam, "true")
	params.Set("only_confirmed", "true")
	if fingerprint != "" {
		params.Set("fingerprint", fingerprint)
	}
	endpoint := fmt.Sprintf("%s/v1/accounts/%s/transactions?%s", c.baseURL, url.PathEscape(addr), params.Encode())
	var resp trxResponse
	if err := c.getJSON(ctx, endpoint, &resp); err != nil {
		return nil, "", err
	}
	out := make([]backfill.HistoryTransfer, 0, len(resp.Data))
	for _, item := range resp.Data {
		if len(item.Ret) > 0 && !strings.EqualFold(item.Ret[0].ContractRet, "SUCCESS") {
			continue
		}
		for cIdx, ct := range item.RawData.Contract {
			if ct.Type != "TransferContract" || ct.Parameter.Value.Amount <= 0 {
				continue
			}
			eventIdx := "tx"
			if cIdx > 0 {
				eventIdx = "tx:" + strconv.Itoa(cIdx)
			}
			out = append(out, backfill.HistoryTransfer{
				BlockHeight:  item.BlockNumber,
				TxHash:       strings.ToLower(strings.TrimSpace(item.TxID)),
				EventIndex:   eventIdx,
				From:         tronaddr.Normalize(ct.Parameter.Value.OwnerAddress),
				To:           tronaddr.Normalize(ct.Parameter.Value.ToAddress),
				Category:     "trx",
				TokenAddress: model.NativeTokenAddress,
				Symbol:       "TRX",
				Decimals:     6,
				AmountRaw:    strconv.FormatInt(ct.Parameter.Value.Amount, 10),
				Timestamp:    uint64(item.BlockTimestamp / 1000),
			})
		}
	}
	return out, resp.Meta.Fingerprint, nil
}

// getJSON 执行带限速与退避重试的 GET JSON 请求。
// getJSON performs a rate-limited, retried HTTP GET request and decodes JSON into dst.
func (c *Client) getJSON(ctx context.Context, endpoint string, dst any) error {
	for attempt := 0; attempt <= c.opts.MaxRetries; attempt++ {
		if err := c.waitRateLimit(ctx); err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return err
		}
		if c.opts.APIKey != "" {
			req.Header.Set("TRON-PRO-API-KEY", c.opts.APIKey)
		}
		resp, err := c.httpClient.Do(req)
		if err != nil {
			if attempt < c.opts.MaxRetries {
				if err := sleepCtx(ctx, time.Duration(attempt+1)*500*time.Millisecond); err != nil {
					return err
				}
				continue
			}
			return err
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
		_ = resp.Body.Close()
		if readErr != nil {
			return readErr
		}
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
			if attempt < c.opts.MaxRetries {
				if err := sleepCtx(ctx, time.Duration(attempt+1)*time.Second); err != nil {
					return err
				}
				continue
			}
			return fmt.Errorf("trongrid returned HTTP %d", resp.StatusCode)
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return fmt.Errorf("trongrid returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
		}
		return json.Unmarshal(body, dst)
	}
	return fmt.Errorf("trongrid request exhausted retries")
}

// waitRateLimit 串行控制最小请求间隔，防止触发 TronGrid 429 限流。
// waitRateLimit paces outgoing requests to respect MinInterval.
func (c *Client) waitRateLimit(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.lastReq.IsZero() {
		wait := c.opts.MinInterval - time.Since(c.lastReq)
		if wait > 0 {
			if err := sleepCtx(ctx, wait); err != nil {
				return err
			}
		}
	}
	c.lastReq = time.Now()
	return nil
}

// parseCategories 解析 TronGrid 回填类别（空切片默认拉取 trx 与 trc20）。
// parseCategories resolves requested categories for TronGrid history queries.
func parseCategories(cats []string) (wantTRX, wantTRC20 bool) {
	if len(cats) == 0 {
		return true, true
	}
	for _, raw := range cats {
		switch strings.ToLower(strings.TrimSpace(raw)) {
		case "trx", "native", "external":
			wantTRX = true
		case "trc20", "erc20":
			wantTRC20 = true
		}
	}
	return wantTRX, wantTRC20
}

// decodePhaseCursor 解码阶段前缀游标；空串默认从首选已启用阶段开始。
// decodePhaseCursor splits a prefixed TronGrid cursor into phase and fingerprint.
func decodePhaseCursor(cursor string, wantTRC20, wantTRX bool) (phase, fp string) {
	if cursor == "" {
		if wantTRC20 {
			return "trc20", ""
		}
		if wantTRX {
			return "trx", ""
		}
		return "", ""
	}
	if strings.HasPrefix(cursor, "trc20:") {
		return "trc20", strings.TrimPrefix(cursor, "trc20:")
	}
	if strings.HasPrefix(cursor, "trx:") {
		return "trx", strings.TrimPrefix(cursor, "trx:")
	}
	if wantTRC20 {
		return "trc20", cursor
	}
	return "trx", cursor
}

// sleepCtx 等待指定时长或提前响应上下文取消。
// sleepCtx sleeps for d or returns early on ctx cancellation.
func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
