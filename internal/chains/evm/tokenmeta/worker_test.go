package tokenmeta

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
)

// fakeTokenMetaStore 记录 Worker 写入的元数据更新，用于验证补全、NATIVE 种子与冷却逻辑。
// fakeTokenMetaStore captures metadata updates emitted by tokenmeta.Worker in unit tests.
type fakeTokenMetaStore struct {
	pending []string
	updated map[string]model.TokenMeta
}

// ListPendingTokens 返回尚未更新的测试合约地址列表。
// ListPendingTokens returns remaining pending test addresses.
func (f *fakeTokenMetaStore) ListPendingTokens(context.Context, uint64, int) ([]string, error) {
	var out []string
	for _, a := range f.pending {
		if _, ok := f.updated[a]; !ok {
			out = append(out, a)
		}
	}
	return out, nil
}

// UpdateTokenMeta 保存更新后的代币元信息。
// UpdateTokenMeta records updated token metadata.
func (f *fakeTokenMetaStore) UpdateTokenMeta(_ context.Context, _ uint64, meta model.TokenMeta) error {
	f.updated[meta.ContractAddress] = meta
	return nil
}

// TestWorkerEnrichNativeAndCooldown 验证 Worker 会初始化 NATIVE、补全正常代币并对失败合约施加冷却。
// TestWorkerEnrichNativeAndCooldown verifies NATIVE seeding, normal enrichment, and cooldown on failing contracts.
func TestWorkerEnrichNativeAndCooldown(t *testing.T) {
	var badCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Params []any `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		callObj := req.Params[0].(map[string]any)
		to := callObj["to"].(string)
		data := callObj["data"].(string)
		w.Header().Set("Content-Type", "application/json")

		if to == "0xbad" {
			badCalls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": 1,
				"error": map[string]any{"code": -32000, "message": "execution reverted"},
			})
			return
		}
		var result string
		switch data {
		case selectorSymbol:
			result = encodeABIString("LINK")
		case selectorName:
			result = encodeABIString("ChainLink Token")
		case selectorDecimals:
			result = "0x0000000000000000000000000000000000000000000000000000000000000012"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": result})
	}))
	defer srv.Close()

	st := &fakeTokenMetaStore{
		pending: []string{"0xbad", "0xlink"},
		updated: make(map[string]model.TokenMeta),
	}
	res := NewResolver(srv.URL, Options{})
	w := NewWorker(res, st, WorkerOptions{
		ChainNetworkID: 1,
		FailCooldown:   time.Minute,
	})

	if err := w.SeedNative(context.Background()); err != nil {
		t.Fatalf("SeedNative failed: %v", err)
	}
	if nat := st.updated[model.NativeTokenAddress]; nat.Symbol != "ETH" || nat.Decimals != 18 {
		t.Fatalf("unexpected seeded NATIVE: %+v", nat)
	}

	n, err := w.RunOnce(context.Background())
	if err != nil || n != 1 {
		t.Fatalf("expected 1 enriched token, got n=%d err=%v", n, err)
	}
	if link := st.updated["0xlink"]; link.Symbol != "LINK" || link.Decimals != 18 {
		t.Fatalf("unexpected LINK meta: %+v", link)
	}
	firstBadCalls := badCalls.Load()
	if firstBadCalls == 0 {
		t.Fatalf("expected bad token to be attempted once")
	}

	// 第二轮立即运行时，0xbad 应处于冷却期，不再重复打 RPC。
	// Second run immediately afterward must skip 0xbad while in cooldown.
	if _, err := w.RunOnce(context.Background()); err != nil {
		t.Fatalf("second RunOnce failed: %v", err)
	}
	if badCalls.Load() != firstBadCalls {
		t.Fatalf("expected 0xbad cooldown to suppress retries: before=%d after=%d", firstBadCalls, badCalls.Load())
	}
}
