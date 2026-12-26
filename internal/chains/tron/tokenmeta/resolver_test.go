package tokenmeta

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	evmtokenmeta "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/evm/tokenmeta"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/storage/memory"
)

// TestTRONTokenMetaResolverAndWorker 验证波场 TRC-20 symbol/name/decimals 解析、NATIVE 初始化与 Worker 协同回填。
// TestTRONTokenMetaResolverAndWorker verifies TRON TRC-20 metadata resolution, NATIVE seeding, and worker integration.
func TestTRONTokenMetaResolverAndWorker(t *testing.T) {
	const usdtNile = "TXYZopYRdj2D9XRtbG411XZZ3kM5VkAeBf"
	var calls int
	var seenKey string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		seenKey = r.Header.Get("TRON-PRO-API-KEY")
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		switch req["function_selector"] {
		case "symbol()":
			// ABI 编码动态字符串 "USDT"。
			// ABI-encoded dynamic string "USDT".
			_ = json.NewEncoder(w).Encode(map[string]any{
				"constant_result": []string{"000000000000000000000000000000000000000000000000000000000000002000000000000000000000000000000000000000000000000000000000000000045553445400000000000000000000000000000000000000000000000000000000"},
			})
		case "name()":
			// ABI 编码动态字符串 "Tether USD"。
			// ABI-encoded dynamic string "Tether USD".
			_ = json.NewEncoder(w).Encode(map[string]any{
				"constant_result": []string{"0000000000000000000000000000000000000000000000000000000000000020000000000000000000000000000000000000000000000000000000000000000a5465746865722055534400000000000000000000000000000000000000000000"},
			})
		case "decimals()":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"constant_result": []string{"0000000000000000000000000000000000000000000000000000000000000006"},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	ctx := context.Background()
	mem := memory.NewIngestMemoryStore()
	netID, _ := mem.EnsureNetwork(ctx, model.NetworkIdentity{ChainType: model.ChainTypeTRON, Network: "tron-nile", NativeChainID: "0xcd8690dc"})
	_ = mem.UpdateTokenMeta(ctx, netID, model.TokenMeta{ContractAddress: usdtNile, TokenType: "TRC20"})

	res := NewResolver(srv.URL, Options{APIKey: "tron-key"})
	w := evmtokenmeta.NewWorker(res, mem, evmtokenmeta.WorkerOptions{ChainNetworkID: netID})

	if err := w.SeedNative(ctx); err != nil {
		t.Fatalf("SeedNative failed: %v", err)
	}
	n, err := w.RunOnce(ctx)
	if err != nil || n != 1 {
		t.Fatalf("RunOnce expected 1 updated TRC20 token, got n=%d err=%v", n, err)
	}
	if seenKey != "tron-key" || calls != 3 {
		t.Fatalf("expected API key forwarded and 3 calls, got key=%q calls=%d", seenKey, calls)
	}
	// 第二次调用应命中内存缓存不再发 HTTP 请求。
	// Second Resolve call should hit the in-memory cache.
	cached, err := res.Resolve(ctx, usdtNile)
	if err != nil || cached.Symbol != "USDT" || cached.Name != "Tether USD" || cached.Decimals != 6 || calls != 3 {
		t.Fatalf("unexpected cached meta %+v calls=%d err=%v", cached, calls, err)
	}
	pending, _ := mem.ListPendingTokens(ctx, netID, 10)
	if len(pending) != 0 {
		t.Fatalf("expected 0 pending tokens after enrichment, got %v", pending)
	}
}
