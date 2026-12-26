package tokenmeta

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
)

const (
	// selectorSymbol 是 ERC-20 symbol() 的 4 字节函数选择器。
	// selectorSymbol is the 4-byte ABI selector for ERC-20 symbol().
	selectorSymbol = "0x95d89b41"
	// selectorName 是 ERC-20 name() 的 4 字节函数选择器。
	// selectorName is the 4-byte ABI selector for ERC-20 name().
	selectorName = "0x06fdde03"
	// selectorDecimals 是 ERC-20 decimals() 的 4 字节函数选择器。
	// selectorDecimals is the 4-byte ABI selector for ERC-20 decimals().
	selectorDecimals = "0x313ce567"
)

// Options 配置 ERC-20 元数据解析器的超时与原生币默认展示信息。
// Options configures HTTP timeout and default native coin metadata for Resolver.
type Options struct {
	// 单次 eth_call HTTP 超时时间（默认 5s）。
	// HTTP request timeout.
	Timeout time.Duration
	// 可选自定义 HTTP 客户端（单测可注入 Mock）。
	// Optional custom HTTP client.
	HTTPClient *http.Client
	// 原生币哨兵地址默认符号（如 ETH）。
	// Default symbol for NATIVE coin.
	NativeSymbol string
	// 原生币默认全称（如 Ether）。
	// Default full name for NATIVE coin.
	NativeName string
	// 原生币默认小数位（默认 18）。
	// Default decimals for NATIVE coin.
	NativeDecimals int
}

// Resolver 通过零额外依赖的 JSON-RPC eth_call 解析并缓存 ERC-20 symbol/name/decimals。
// Resolver resolves and caches ERC-20 symbol/name/decimals via stdlib JSON-RPC eth_call requests.
type Resolver struct {
	// JSON-RPC 节点 URL。
	// Target JSON-RPC endpoint URL.
	rpcURL string
	// 复用的 HTTP 客户端。
	// Shared HTTP client.
	httpClient *http.Client
	// 原生币默认符号。
	// Default native coin symbol.
	nativeSymbol string
	// 原生币默认名称。
	// Default native coin name.
	nativeName string
	// 原生币默认小数位。
	// Default native coin decimals.
	nativeDecimals int

	// 读写锁，保护 cache 内存缓存并发访问安全。
	// Read-write mutex protecting the token metadata cache.
	mu sync.RWMutex
	// 小写合约地址 -> 已解析元数据缓存。
	// Cache mapping lowercase contract address to TokenMeta.
	cache map[string]model.TokenMeta
}

// NewResolver 创建带并发安全内存缓存的代币元数据解析器。
// NewResolver constructs a token metadata resolver with a concurrency-safe in-memory cache.
func NewResolver(rpcURL string, opts Options) *Resolver {
	hc := opts.HTTPClient
	if hc == nil {
		timeout := opts.Timeout
		if timeout <= 0 {
			timeout = 5 * time.Second
		}
		hc = &http.Client{Timeout: timeout}
	}
	nativeSym := opts.NativeSymbol
	if nativeSym == "" {
		nativeSym = "ETH"
	}
	nativeName := opts.NativeName
	if nativeName == "" {
		nativeName = "Ether"
	}
	nativeDec := opts.NativeDecimals
	if nativeDec <= 0 {
		nativeDec = 18
	}
	return &Resolver{
		rpcURL:         strings.TrimSpace(rpcURL),
		httpClient:     hc,
		nativeSymbol:   nativeSym,
		nativeName:     nativeName,
		nativeDecimals: nativeDec,
		cache:          make(map[string]model.TokenMeta),
	}
}

// Resolve 查询并缓存指定合约的 symbol/name/decimals；原生哨兵地址 NATIVE 直接返回默认原生币信息。
// Resolve fetches and caches symbol/name/decimals for a token contract, returning defaults for NATIVE.
func (r *Resolver) Resolve(ctx context.Context, contractAddr string) (model.TokenMeta, error) {
	trimmed := strings.TrimSpace(contractAddr)
	if trimmed == "" {
		return model.TokenMeta{}, fmt.Errorf("empty token address")
	}
	if strings.EqualFold(trimmed, model.NativeTokenAddress) {
		return model.TokenMeta{
			ContractAddress: model.NativeTokenAddress,
			Symbol:          r.nativeSymbol,
			Name:            r.nativeName,
			Decimals:        r.nativeDecimals,
			TokenType:       "NATIVE",
		}, nil
	}

	key := strings.ToLower(trimmed)
	r.mu.RLock()
	if cached, ok := r.cache[key]; ok {
		r.mu.RUnlock()
		return cached, nil
	}
	r.mu.RUnlock()

	if r.rpcURL == "" {
		return model.TokenMeta{}, fmt.Errorf("tokenmeta rpc url is empty")
	}

	// 依次调用 symbol()、name()、decimals()；允许部分旧合约缺失个别字段。
	// Invoke symbol(), name(), and decimals(), tolerating partial implementations on legacy tokens.
	symRaw, errSym := r.ethCall(ctx, key, selectorSymbol)
	nameRaw, errName := r.ethCall(ctx, key, selectorName)
	decRaw, errDec := r.ethCall(ctx, key, selectorDecimals)
	if errSym != nil && errName != nil && errDec != nil {
		return model.TokenMeta{}, fmt.Errorf("resolve token %s failed: symbol=%v name=%v decimals=%v", key, errSym, errName, errDec)
	}

	meta := model.TokenMeta{
		ContractAddress: key,
		TokenType:       "ERC20",
	}
	if errSym == nil {
		if s, err := decodeABIString(symRaw); err == nil {
			meta.Symbol = s
		}
	}
	if errName == nil {
		if n, err := decodeABIString(nameRaw); err == nil {
			meta.Name = n
		}
	}
	if errDec == nil {
		if d, err := decodeABIUint8(decRaw); err == nil {
			meta.Decimals = d
		}
	}

	r.mu.Lock()
	r.cache[key] = meta
	r.mu.Unlock()
	return meta, nil
}

// rpcCallRequest 表示单个 eth_call JSON-RPC 请求体。
// rpcCallRequest models a single JSON-RPC eth_call request payload.
type rpcCallRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int    `json:"id"`
	Method  string `json:"method"`
	Params  []any  `json:"params"`
}

// rpcCallResponse 表示单个 JSON-RPC 响应体。
// rpcCallResponse models a single JSON-RPC response payload.
type rpcCallResponse struct {
	Result string `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// ethCall 向 RPC 节点发送只读 eth_call 请求并返回原始十六进制结果。
// ethCall executes a read-only JSON-RPC eth_call and returns the raw hex result string.
func (r *Resolver) ethCall(ctx context.Context, to, data string) (string, error) {
	bodyBytes, err := json.Marshal(rpcCallRequest{
		JSONRPC: "2.0",
		ID:      1,
		Method:  "eth_call",
		Params:  []any{map[string]string{"to": to, "data": data}, "latest"},
	})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.rpcURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := r.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("rpc http %d", resp.StatusCode)
	}
	var rpcResp rpcCallResponse
	if err := json.NewDecoder(resp.Body).Decode(&rpcResp); err != nil {
		return "", err
	}
	if rpcResp.Error != nil {
		return "", fmt.Errorf("rpc error %d: %s", rpcResp.Error.Code, rpcResp.Error.Message)
	}
	return rpcResp.Result, nil
}

// DecodeABIString 兼容标准 ABI 动态 string 与历史合约返回的定长 bytes32 字符串。
// DecodeABIString decodes both standard ABI dynamic strings and legacy fixed-width bytes32 strings.
func DecodeABIString(rawHex string) (string, error) {
	return decodeABIString(rawHex)
}

// DecodeABIUint8 解析 ERC-20/TRC-20 decimals() 返回的 uint8/uint256 十六进制整数。
// DecodeABIUint8 decodes the ABI-encoded integer returned by ERC-20/TRC-20 decimals().
func DecodeABIUint8(rawHex string) (int, error) {
	return decodeABIUint8(rawHex)
}

// decodeABIString 兼容标准 ABI 动态 string 与历史合约返回的定长 bytes32 字符串。
// decodeABIString decodes both standard ABI dynamic strings and legacy fixed-width bytes32 strings.
func decodeABIString(rawHex string) (string, error) {
	cleaned := strings.TrimPrefix(strings.TrimSpace(rawHex), "0x")
	cleaned = strings.TrimPrefix(cleaned, "0X")
	if cleaned == "" {
		return "", nil
	}
	if len(cleaned)%2 != 0 {
		cleaned = "0" + cleaned
	}
	data, err := hex.DecodeString(cleaned)
	if err != nil {
		return "", err
	}
	if len(data) == 0 {
		return "", nil
	}
	// 定长 bytes32 返回（如老版本 MKR / DAI）：去除末尾空字节即可。
	// Legacy fixed bytes32 return (e.g., old MKR): trim trailing NUL bytes.
	if len(data) == 32 {
		return strings.TrimSpace(string(bytes.TrimRight(data, "\x00"))), nil
	}
	// 标准动态 string：前 32 字节是偏移量，偏移处 32 字节是长度，其后为 UTF-8 内容。
	// Standard dynamic ABI string: offset word, length word, then UTF-8 bytes.
	if len(data) < 64 {
		return "", fmt.Errorf("abi string payload too short: %d bytes", len(data))
	}
	offset := new(big.Int).SetBytes(data[:32]).Uint64()
	if offset+32 > uint64(len(data)) {
		return "", fmt.Errorf("abi string offset out of range: %d", offset)
	}
	length := new(big.Int).SetBytes(data[offset : offset+32]).Uint64()
	start := offset + 32
	if start+length > uint64(len(data)) {
		return "", fmt.Errorf("abi string length out of range: %d", length)
	}
	return strings.TrimSpace(string(bytes.Trim(data[start:start+length], "\x00"))), nil
}

// decodeABIUint8 解析 ERC-20 decimals() 返回的 uint8/uint256 十六进制整数。
// decodeABIUint8 decodes the ABI-encoded integer returned by ERC-20 decimals().
func decodeABIUint8(rawHex string) (int, error) {
	cleaned := strings.TrimPrefix(strings.TrimSpace(rawHex), "0x")
	cleaned = strings.TrimPrefix(cleaned, "0X")
	if cleaned == "" {
		return 0, fmt.Errorf("empty decimals payload")
	}
	if len(cleaned)%2 != 0 {
		cleaned = "0" + cleaned
	}
	data, err := hex.DecodeString(cleaned)
	if err != nil {
		return 0, err
	}
	val := new(big.Int).SetBytes(data)
	if !val.IsInt64() || val.Int64() < 0 || val.Int64() > 255 {
		return 0, fmt.Errorf("decimals out of uint8 range: %s", val.String())
	}
	return int(val.Int64()), nil
}
