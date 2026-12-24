package tokenmeta

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
)

// encodeABIString 将测试字符串编码为标准 ABI 动态 string 十六进制返回值。
// encodeABIString encodes a string as a standard ABI dynamic string hex response for tests.
func encodeABIString(s string) string {
	b := []byte(s)
	var buf bytes.Buffer
	offset := make([]byte, 32)
	offset[31] = 32
	length := make([]byte, 32)
	new(big.Int).SetUint64(uint64(len(b))).FillBytes(length)
	buf.Write(offset)
	buf.Write(length)
	buf.Write(b)
	if rem := len(b) % 32; rem != 0 {
		buf.Write(make([]byte, 32-rem))
	}
	return "0x" + hex.EncodeToString(buf.Bytes())
}

// encodeBytes32 将短字符串右补零编码为历史合约 bytes32 返回值。
// encodeBytes32 right-pads a string into a legacy 32-byte ABI response.
func encodeBytes32(s string) string {
	var b [32]byte
	copy(b[:], s)
	return "0x" + hex.EncodeToString(b[:])
}

// TestResolverDynamicBytes32NativeAndCache 验证标准 string、旧版 bytes32、NATIVE 默认值与内存缓存命中。
// TestResolverDynamicBytes32NativeAndCache verifies dynamic strings, legacy bytes32, NATIVE defaults, and caching.
func TestResolverDynamicBytes32NativeAndCache(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var req struct {
			Method string `json:"method"`
			Params []any  `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		callObj := req.Params[0].(map[string]any)
		to := callObj["to"].(string)
		data := callObj["data"].(string)
		w.Header().Set("Content-Type", "application/json")

		var result string
		switch to {
		case "0xusdc":
			switch data {
			case selectorSymbol:
				result = encodeABIString("USDC")
			case selectorName:
				result = encodeABIString("USD Coin")
			case selectorDecimals:
				result = "0x0000000000000000000000000000000000000000000000000000000000000006"
			}
		case "0xmkr":
			switch data {
			case selectorSymbol:
				result = encodeBytes32("MKR")
			case selectorName:
				result = encodeBytes32("Maker")
			case selectorDecimals:
				result = "0x0000000000000000000000000000000000000000000000000000000000000012"
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": result})
	}))
	defer srv.Close()

	res := NewResolver(srv.URL, Options{})
	ctx := context.Background()

	// 1) NATIVE 哨兵地址直接返回默认值，不发 RPC。
	// 1) NATIVE sentinel address returns defaults without hitting RPC.
	nat, err := res.Resolve(ctx, model.NativeTokenAddress)
	if err != nil || nat.Symbol != "ETH" || nat.Decimals != 18 || calls.Load() != 0 {
		t.Fatalf("unexpected NATIVE meta: %+v calls=%d err=%v", nat, calls.Load(), err)
	}

	// 2) 标准动态 ABI 字符串 + 第二次读取命中缓存。
	// 2) Standard dynamic ABI string resolves and subsequent reads hit the cache.
	usdc, err := res.Resolve(ctx, "0xUSDC")
	if err != nil || usdc.Symbol != "USDC" || usdc.Name != "USD Coin" || usdc.Decimals != 6 {
		t.Fatalf("unexpected USDC meta: %+v err=%v", usdc, err)
	}
	if calls.Load() != 3 {
		t.Fatalf("expected 3 eth_call requests, got %d", calls.Load())
	}
	usdcCached, err := res.Resolve(ctx, "0xusdc")
	if err != nil || usdcCached.Symbol != "USDC" || calls.Load() != 3 {
		t.Fatalf("expected cache hit with no extra RPC calls, got %+v calls=%d err=%v", usdcCached, calls.Load(), err)
	}

	// 3) 兼容旧版 bytes32 定长返回值。
	// 3) Legacy bytes32 responses decode cleanly.
	mkr, err := res.Resolve(ctx, "0xmkr")
	if err != nil || mkr.Symbol != "MKR" || mkr.Name != "Maker" || mkr.Decimals != 18 {
		t.Fatalf("unexpected MKR meta: %+v err=%v", mkr, err)
	}
}
