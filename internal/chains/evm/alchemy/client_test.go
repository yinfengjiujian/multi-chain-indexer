package alchemy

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

// TestGetAssetTransfersPaginationAndRetry 验证分页解析、精确 uint256 rawContract.value 及 429 自动重试。
// TestGetAssetTransfersPaginationAndRetry verifies pagination, exact hex amounts, and HTTP 429 retries.
func TestGetAssetTransfersPaginationAndRetry(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"result": map[string]any{
				"pageKey": "next-page-1",
				"transfers": []map[string]any{
					{
						"blockNum": "0x64",
						"uniqueId": "0xtx1:external",
						"hash":     "0xTX1",
						"from":     "0xAAA",
						"to":       "0xBBB",
						"asset":    "ETH",
						"category": "external",
						"rawContract": map[string]any{
							"value":   "0xde0b6b3a7640000",
							"address": "",
							"decimal": "0x12",
						},
						"metadata": map[string]any{"blockTimestamp": "2026-01-01T00:00:00Z"},
					},
					{
						"blockNum": "0x65",
						"uniqueId": "0xtx2:log:3",
						"hash":     "0xTX2",
						"from":     "0xAAA",
						"to":       "0xCCC",
						"asset":    "USDC",
						"category": "erc20",
						"rawContract": map[string]any{
							"value":   "0xf4240",
							"address": "0xUSDC",
							"decimal": "0x6",
						},
						"metadata": map[string]any{"blockTimestamp": "2026-01-01T00:00:12Z"},
					},
				},
			},
		})
	}))
	defer srv.Close()

	c := NewClient(srv.URL, Options{
		MinInterval: time.Millisecond,
		MaxRetries:  2,
		HTTPClient:  srv.Client(),
	})

	page, err := c.GetAssetTransfers(context.Background(), TransferQuery{
		FromBlock:   0,
		ToBlock:     0,
		FromAddress: "0xaaa",
	})
	if err != nil {
		t.Fatalf("GetAssetTransfers failed: %v", err)
	}
	if attempts.Load() != 2 || page.PageKey != "next-page-1" || len(page.Transfers) != 2 {
		t.Fatalf("unexpected page result: attempts=%d page=%+v", attempts.Load(), page)
	}
	eth := page.Transfers[0]
	if eth.TokenAddress != model.NativeTokenAddress || eth.Amount.String() != "1000000000000000000" || eth.BlockHeight != 100 || eth.UniqueID != "tx" {
		t.Fatalf("unexpected native item: %+v", eth)
	}
	usdc := page.Transfers[1]
	if usdc.TokenAddress != "0xusdc" || usdc.Decimals != 6 || usdc.Amount.String() != "1000000" || usdc.Symbol != "USDC" || usdc.UniqueID != "3" {
		t.Fatalf("unexpected erc20 item: %+v", usdc)
	}
}
