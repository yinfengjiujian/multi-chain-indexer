package helius

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	coreerrors "github.com/yinfengjiujian/multi-chain-indexer/internal/core/errors"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/engine/backfill"
)

// Options 配置 Helius Enhanced Transactions 历史回填客户端。
// Options configures the Helius Enhanced Transactions API history provider.
type Options struct {
	// Helius 根地址（主网 https://api.helius.xyz / 测试网 https://api-devnet.helius.xyz）。
	// Helius API base URL (mainnet or devnet).
	BaseURL string
	// Helius API Key（仅通过环境变量注入，禁止日志打印）。
	// Helius API key injected via env vars.
	APIKey string
	// 单次 HTTP 超时时间（默认 15s）。
	// HTTP request timeout (default 15s).
	Timeout time.Duration
	// 可选自定义 HTTP 客户端（单测注入）。
	// Optional custom HTTP client for testing.
	HTTPClient *http.Client
}

// enhancedTx 描述 Helius /v0/addresses/{addr}/transactions 返回的单笔增强交易结构。
// enhancedTx models one item from Helius's Enhanced Transactions API.
type enhancedTx struct {
	Signature       string           `json:"signature"`
	Slot            uint64           `json:"slot"`
	Timestamp       int64            `json:"timestamp"`
	NativeTransfers []nativeTransfer `json:"nativeTransfers"`
	TokenTransfers  []tokenTransfer  `json:"tokenTransfers"`
}

// nativeTransfer 描述增强交易中的原生 SOL 转账项。
// nativeTransfer models a native SOL transfer item.
type nativeTransfer struct {
	FromUserAccount string `json:"fromUserAccount"`
	ToUserAccount   string `json:"toUserAccount"`
	Amount          int64  `json:"amount"`
}

// tokenTransfer 描述增强交易中的 SPL Token 转账项。
// tokenTransfer models an SPL token transfer item.
type tokenTransfer struct {
	FromUserAccount string      `json:"fromUserAccount"`
	ToUserAccount   string      `json:"toUserAccount"`
	Mint            string      `json:"mint"`
	TokenAmount     json.Number `json:"tokenAmount"`
}

// Provider 将 Helius 增强交易 API 适配为跨链 backfill.HistoryProvider 插件。
// Provider adapts Helius Enhanced Transactions API to backfill.HistoryProvider.
type Provider struct {
	// 根地址。
	// Base API URL.
	baseURL string
	// API Key。
	// API key.
	apiKey string
	// 底层 HTTP 客户端。
	// HTTP client.
	httpClient *http.Client
}

// 编译期断言，确保 Provider 实现 backfill.HistoryProvider 接口。
// Compile-time check verifying Provider satisfies backfill.HistoryProvider.
var _ backfill.HistoryProvider = (*Provider)(nil)

// NewProvider 创建 Helius 历史回填插件实例。
// NewProvider constructs a Helius HistoryProvider.
func NewProvider(opts Options) (*Provider, error) {
	base := strings.TrimRight(strings.TrimSpace(opts.BaseURL), "/")
	if base == "" {
		base = "https://api.helius.xyz"
	}
	key := strings.TrimSpace(opts.APIKey)
	if key == "" {
		return nil, fmt.Errorf("%w: helius api key must not be empty", coreerrors.ErrFatalConfig)
	}
	to := opts.Timeout
	if to <= 0 {
		to = 15 * time.Second
	}
	hc := opts.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: to}
	}
	return &Provider{baseURL: base, apiKey: key, httpClient: hc}, nil
}

// Name 返回历史插件标识 "helius"。
// Name returns the provider key "helius".
func (p *Provider) Name() string { return "helius" }

// ChainType 返回固定链家族 solana。
// ChainType returns model.ChainTypeSolana.
func (p *Provider) ChainType() model.ChainType { return model.ChainTypeSolana }

// FetchTransfers 按地址与 before 签名分页拉取 Solana 历史转账（原生 SOL 与 SPL）。
// FetchTransfers fetches one page of Solana native and SPL transfers using before-signature pagination.
func (p *Provider) FetchTransfers(ctx context.Context, q backfill.HistoryQuery) (backfill.HistoryPage, error) {
	addr := strings.TrimSpace(q.FromAddr)
	if addr == "" {
		addr = strings.TrimSpace(q.ToAddr)
	}
	if addr == "" {
		return backfill.HistoryPage{}, nil
	}

	u := fmt.Sprintf("%s/v0/addresses/%s/transactions?api-key=%s&limit=100",
		p.baseURL, url.PathEscape(addr), url.QueryEscape(p.apiKey))
	if before := strings.TrimSpace(q.PageKey); before != "" {
		u += "&before=" + url.QueryEscape(before)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return backfill.HistoryPage{}, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := p.httpClient.Do(req)
	if err != nil {
		return backfill.HistoryPage{}, fmt.Errorf("%w: helius request: %v", coreerrors.ErrRetryable, err)
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	_ = resp.Body.Close()
	if readErr != nil {
		return backfill.HistoryPage{}, fmt.Errorf("%w: read helius response: %v", coreerrors.ErrRetryable, readErr)
	}
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
		return backfill.HistoryPage{}, fmt.Errorf("%w: helius returned HTTP %d", coreerrors.ErrRetryable, resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return backfill.HistoryPage{}, fmt.Errorf("helius returned HTTP %d", resp.StatusCode)
	}

	var txs []enhancedTx
	if err := json.Unmarshal(body, &txs); err != nil {
		return backfill.HistoryPage{}, fmt.Errorf("decode helius transactions: %w", err)
	}
	if len(txs) == 0 {
		return backfill.HistoryPage{}, nil
	}

	items := make([]backfill.HistoryTransfer, 0, len(txs))
	for _, tx := range txs {
		if q.FromBlock > 0 && tx.Slot < q.FromBlock {
			continue
		}
		if q.ToBlock > 0 && tx.Slot > q.ToBlock {
			continue
		}
		for i, nt := range tx.NativeTransfers {
			if nt.Amount <= 0 {
				continue
			}
			items = append(items, backfill.HistoryTransfer{
				BlockHeight:  tx.Slot,
				TxHash:       tx.Signature,
				EventIndex:   "alc:sol:" + strconv.Itoa(i),
				From:         nt.FromUserAccount,
				To:           nt.ToUserAccount,
				Category:     "native",
				TokenAddress: model.NativeTokenAddress,
				Symbol:       "SOL",
				Decimals:     9,
				AmountRaw:    strconv.FormatInt(nt.Amount, 10),
				Timestamp:    safeUnix(tx.Timestamp),
			})
		}
		for i, tt := range tx.TokenTransfers {
			if tt.Mint == "" {
				continue
			}
			amtStr, err := decimalAmount(tt.TokenAmount)
			if err != nil {
				return backfill.HistoryPage{}, fmt.Errorf("helius tx %s token transfer %d: %w", tx.Signature, i, err)
			}
			if amtStr == "" {
				continue
			}
			items = append(items, backfill.HistoryTransfer{
				BlockHeight:  tx.Slot,
				TxHash:       tx.Signature,
				EventIndex:   "alc:spl:" + strconv.Itoa(i),
				From:         tt.FromUserAccount,
				To:           tt.ToUserAccount,
				Category:     "spl",
				TokenAddress: tt.Mint,
				AmountRaw:    amtStr,
				Timestamp:    safeUnix(tx.Timestamp),
			})
		}
	}

	nextKey := ""
	if len(txs) >= 100 {
		nextKey = txs[len(txs)-1].Signature
	}
	return backfill.HistoryPage{Transfers: items, PageKey: nextKey}, nil
}

// safeUnix 将可能为负数的 Unix 秒安全转换为 uint64。
// safeUnix converts a possibly negative Unix timestamp to uint64.
func safeUnix(ts int64) uint64 {
	if ts <= 0 {
		return 0
	}
	return uint64(ts)
}

// decimalAmount 将正 JSON 金额精确展开为十进制；缺失或非正金额返回空串。
// decimalAmount expands a positive JSON amount exactly, returning empty for absent or nonpositive amounts.
func decimalAmount(amount json.Number) (string, error) {
	s := amount.String()
	if s == "" || s[0] == '-' {
		return "", nil
	}
	var exponent int64
	if pos := strings.IndexAny(s, "eE"); pos >= 0 {
		// 限制展开长度，避免远超链上精度的指数导致不受限的内存分配。
		// Bound expansion to avoid unbounded allocations for exponents far beyond on-chain precision.
		var err error
		exponent, err = strconv.ParseInt(s[pos+1:], 10, 16)
		if err != nil {
			return "", fmt.Errorf("unsupported tokenAmount exponent: %w", err)
		}
		s = s[:pos]
	}
	whole, fraction, _ := strings.Cut(s, ".")
	digits := whole + fraction
	point := len(whole) + int(exponent)
	switch {
	case point <= 0:
		whole, fraction = "0", strings.Repeat("0", -point)+digits
	case point >= len(digits):
		whole, fraction = digits+strings.Repeat("0", point-len(digits)), ""
	default:
		whole, fraction = digits[:point], digits[point:]
	}
	whole, fraction = strings.TrimLeft(whole, "0"), strings.TrimRight(fraction, "0")
	if fraction == "" {
		return whole, nil
	}
	if whole == "" {
		whole = "0"
	}
	return whole + "." + fraction, nil
}
