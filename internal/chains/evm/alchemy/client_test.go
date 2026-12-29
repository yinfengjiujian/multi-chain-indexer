package alchemy

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/chains/evm/mapper"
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
	if eth.TokenAddress != model.NativeTokenAddress || eth.Amount.String() != "1000000000000000000" || eth.BlockHeight != 100 || eth.EventIndex != "tx" {
		t.Fatalf("unexpected native item: %+v", eth)
	}
	usdc := page.Transfers[1]
	if usdc.TokenAddress != "0xusdc" || usdc.Decimals != 6 || usdc.Amount.String() != "1000000" || usdc.Symbol != "USDC" || usdc.EventIndex != "3" {
		t.Fatalf("unexpected erc20 item: %+v", usdc)
	}
}

// TestExplicitTransferIdentities 验证显式日志位置与内部/外部原生转账的不同身份。
// TestExplicitTransferIdentities verifies explicit log positions and distinct internal/external native identities.
func TestExplicitTransferIdentities(t *testing.T) {
	page, err := (&Client{}).parseAssetTransfersResponse(context.Background(), []byte(`{"result":{"transfers":[
			{"hash":"0xabc","category":"erc20","from":"a","to":"b","logIndex":"0x0a","rawContract":{"address":"c","value":"0x1"}},
			{"hash":"0xabc","category":"erc20","from":"a","to":"b","uniqueId":"0xabc:log:011","rawContract":{"address":"c","value":"0x1"}},
			{"hash":"0xabc","category":"internal","uniqueId":"0xabc:internal:0"},
			{"hash":"0xabc","category":"external"}]}}`))
	if err != nil || len(page.Transfers) != 4 {
		t.Fatalf("page=%+v err=%v", page, err)
	}
	for i, want := range []string{"10", "11", "alc:0xabc:internal:0", "tx"} {
		if got := page.Transfers[i].EventIndex; got != want {
			t.Errorf("transfer %d has index %q, want %q", i, got, want)
		}
	}
}

// TestReceiptLogIdentity 验证不透明 ID 使用真实回执位置，并在无匹配或有歧义时拒绝整页。
// TestReceiptLogIdentity verifies opaque IDs use receipt positions and ambiguous or absent matches fail the page.
func TestReceiptLogIdentity(t *testing.T) {
	from, to, contract := fmt.Sprintf("0x%040x", 1), fmt.Sprintf("0x%040x", 2), fmt.Sprintf("0x%040x", 3)
	for _, tc := range []struct {
		name, category, uid string
		values              []int
		want                string
	}{
		{"erc20", "erc20", "opaque", []int{9, 8}, "37"},
		{"erc721", "erc721", "other:log:0", []int{9, 8}, "37"},
		{"ambiguous", "erc20", "hash:log:?", []int{8, 8}, ""},
		{"unmatched", "erc20", "", []int{9}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					Method string
					Params []string
				}
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Method != "eth_getTransactionReceipt" || len(req.Params) != 1 || req.Params[0] != "hash" {
					t.Errorf("unexpected receipt request %+v: %v", req, err)
				}
				requests.Add(1)
				var logs []map[string]any
				for i, v := range tc.values {
					data := fmt.Sprintf("0x%064x", v)
					topics := []string{mapper.TransferEventTopic.Hex(), common.HexToHash(from).Hex(), common.HexToHash(to).Hex()}
					if tc.category == "erc721" {
						topics, data = append(topics, data), "0x"
					}
					logs = append(logs, map[string]any{"address": contract, "topics": topics, "data": data, "logIndex": fmt.Sprintf("0x%x", 36+i)})
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"result": map[string]any{"transactionHash": "hash", "blockNumber": "0x5", "logs": logs}})
			}))
			defer srv.Close()
			item := map[string]any{"hash": "hash", "category": tc.category, "uniqueId": tc.uid, "blockNum": "0x5", "from": from, "to": to, "tokenId": "0x8", "rawContract": map[string]string{"address": contract, "value": "0x8"}}
			raw, err := json.Marshal(map[string]any{"result": map[string]any{"transfers": []map[string]any{item, item}}})
			if err != nil {
				t.Fatal(err)
			}
			page, err := NewClient(srv.URL, Options{}).parseAssetTransfersResponse(context.Background(), raw)
			if tc.want == "" {
				if err == nil || len(page.Transfers) != 0 {
					t.Fatalf("expected failed page, got %+v err=%v", page, err)
				}
			} else if err != nil || len(page.Transfers) != 2 || page.Transfers[0].EventIndex != tc.want || page.Transfers[1].EventIndex != tc.want {
				t.Fatalf("expected index %s: page=%+v err=%v", tc.want, page, err)
			}
			if requests.Load() != 1 {
				t.Errorf("expected one receipt lookup, got %d", requests.Load())
			}
		})
	}
}
