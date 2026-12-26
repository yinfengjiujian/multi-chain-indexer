package tokenmeta

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	evmtokenmeta "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/evm/tokenmeta"
	tronaddr "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/tron/address"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
)

const (
	// callerBlackhole 是调用只读 triggerconstantcontract 时使用的默认发送方地址（波场黑洞地址）。
	// callerBlackhole is the default owner_address used for read-only triggerconstantcontract calls.
	callerBlackhole = "T9yD14Nj9j7xAB4dbGeiX9h8unkKHxuWwb"
)

// Options 配置波场 TRC-20 元数据解析器的超时、可选 API Key 与 HTTP 客户端。
// Options configures HTTP timeout, optional TronGrid API key, and HTTP client for TRON token metadata.
type Options struct {
	// 可选 TronGrid API Key（请求头 TRON-PRO-API-KEY）。
	// Optional TronGrid API key sent via TRON-PRO-API-KEY.
	APIKey string
	// 单次 HTTP 请求超时时间（默认 8s）。
	// Per-request timeout (default 8s).
	Timeout time.Duration
	// 可选自定义 HTTP 客户端（单测可注入 Mock）。
	// Optional custom HTTP client for testing.
	HTTPClient *http.Client
}

// triggerResponse 描述 /wallet/triggerconstantcontract 返回结构。
// triggerResponse models the JSON payload returned by /wallet/triggerconstantcontract.
type triggerResponse struct {
	ConstantResult []string `json:"constant_result"`
	Result         struct {
		Result  bool   `json:"result"`
		Message string `json:"message"`
	} `json:"result"`
}

// Resolver 通过波场 /wallet/triggerconstantcontract 解析并缓存 TRC-20 的 symbol/name/decimals。
// Resolver resolves and caches TRC-20 symbol/name/decimals via /wallet/triggerconstantcontract.
type Resolver struct {
	// 波场节点根 URL（不含末尾斜杠）。
	// TRON HTTP API base URL without trailing slash.
	baseURL string
	// 可选 TronGrid API Key。
	// Optional TronGrid API key.
	apiKey string
	// 复用的 HTTP 客户端。
	// Shared HTTP client.
	httpClient *http.Client

	// 读写锁，保护 cache 内存缓存并发安全。
	// Read-write mutex guarding the metadata cache.
	mu sync.RWMutex
	// Base58 合约地址 -> 已解析元数据缓存。
	// Case-sensitive Base58 contract address -> TokenMeta cache.
	cache map[string]model.TokenMeta
}

// NewResolver 创建波场 TRC-20 元数据解析器。
// NewResolver constructs a TRON TRC-20 token metadata resolver.
func NewResolver(baseURL string, opts Options) *Resolver {
	hc := opts.HTTPClient
	if hc == nil {
		timeout := opts.Timeout
		if timeout <= 0 {
			timeout = 8 * time.Second
		}
		hc = &http.Client{Timeout: timeout}
	}
	return &Resolver{
		baseURL:    strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		apiKey:     strings.TrimSpace(opts.APIKey),
		httpClient: hc,
		cache:      make(map[string]model.TokenMeta),
	}
}

// Resolve 查询并缓存 TRC-20 symbol/name/decimals；原生哨兵地址 NATIVE 直接返回 TRX / 6。
// Resolve queries and caches TRC-20 metadata, returning TRX (decimals=6) for NATIVE.
func (r *Resolver) Resolve(ctx context.Context, contractAddr string) (model.TokenMeta, error) {
	trimmed := strings.TrimSpace(contractAddr)
	if trimmed == "" {
		return model.TokenMeta{}, fmt.Errorf("empty tron token address")
	}
	if strings.EqualFold(trimmed, model.NativeTokenAddress) {
		return model.TokenMeta{
			ContractAddress: model.NativeTokenAddress,
			Symbol:          "TRX",
			Name:            "TRON",
			Decimals:        6,
			TokenType:       "NATIVE",
		}, nil
	}

	b58 := tronaddr.Normalize(trimmed)
	r.mu.RLock()
	if cached, ok := r.cache[b58]; ok {
		r.mu.RUnlock()
		return cached, nil
	}
	r.mu.RUnlock()

	if !tronaddr.IsValid(b58) {
		return model.TokenMeta{}, fmt.Errorf("invalid tron token address %q", b58)
	}

	meta := model.TokenMeta{
		ContractAddress: b58,
		TokenType:       "TRC20",
	}
	if symHex, err := r.triggerConstant(ctx, b58, "symbol()"); err == nil && symHex != "" {
		if sym, decErr := evmtokenmeta.DecodeABIString(symHex); decErr == nil {
			meta.Symbol = sym
		}
	}
	if nameHex, err := r.triggerConstant(ctx, b58, "name()"); err == nil && nameHex != "" {
		if name, decErr := evmtokenmeta.DecodeABIString(nameHex); decErr == nil {
			meta.Name = name
		}
	}
	if decHex, err := r.triggerConstant(ctx, b58, "decimals()"); err == nil && decHex != "" {
		if dec, decErr := evmtokenmeta.DecodeABIUint8(decHex); decErr == nil {
			meta.Decimals = dec
		}
	}

	r.mu.Lock()
	r.cache[b58] = meta
	r.mu.Unlock()
	return meta, nil
}

// triggerConstant 调用波场 /wallet/triggerconstantcontract 执行只读合约函数并返回首段结果 hex。
// triggerConstant calls /wallet/triggerconstantcontract for a zero-arg view function and returns constant_result[0].
func (r *Resolver) triggerConstant(ctx context.Context, contractB58, fnSig string) (string, error) {
	payload, err := json.Marshal(map[string]any{
		"owner_address":     callerBlackhole,
		"contract_address":  contractB58,
		"function_selector": fnSig,
		"visible":           true,
	})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.baseURL+"/wallet/triggerconstantcontract", bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if r.apiKey != "" {
		req.Header.Set("TRON-PRO-API-KEY", r.apiKey)
	}
	resp, err := r.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("tron triggerconstantcontract http %d", resp.StatusCode)
	}
	var out triggerResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", err
	}
	if len(out.ConstantResult) == 0 {
		return "", fmt.Errorf("empty constant_result for %s", fnSig)
	}
	return out.ConstantResult[0], nil
}
