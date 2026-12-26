package tron_test

import (
	"context"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	tronaddr "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/tron/address"
	tronclient "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/tron/client"
	trondeco "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/tron/decoder"
	tronfinality "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/tron/finality"
	tronplanner "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/tron/planner"
	tronscanner "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/tron/scanner"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/chains/tron/trongrid"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/engine/backfill"
)

// TestTRONFullPipelineMock 验证波场 Client -> Finality -> Planner -> Scanner -> Decoder -> TronGrid 全链路闭环。
// TestTRONFullPipelineMock exercises TRON client, finality, planner, scanner, decoders, and TronGrid provider end to end.
func TestTRONFullPipelineMock(t *testing.T) {
	ctx := context.Background()
	const (
		genHash    = "0000000000000000d698d4192c56cb6be724a558448e2684802de4d6cd8690dc"
		blackHex20 = "0000000000000000000000000000000000000000"
		aliceHex41 = "4194b5e4e359c1e4be860256c95a3a49976b3ab2b3"
		bobHex41   = "416ae3171fd5ac6cf13b29b59451ec1b70e471ad53"
		tokHex20   = "4b82f83e55ad8eeaec5068a41465235c02858802"
	)
	aliceB58, _ := tronaddr.HexToBase58(aliceHex41)
	bobB58, _ := tronaddr.HexToBase58(bobHex41)
	tokB58, _ := tronaddr.HexToBase58(tokHex20)

	var seenAPIKey string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAPIKey = r.Header.Get("TRON-PRO-API-KEY")
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/wallet/getnowblock":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"blockID":      "0000block100",
				"block_header": map[string]any{"raw_data": map[string]any{"number": 100, "parentHash": "0000block99", "timestamp": 1700000000000}},
			})
		case r.URL.Path == "/walletsolidity/getnowblock":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"blockID":      "0000block80",
				"block_header": map[string]any{"raw_data": map[string]any{"number": 80, "parentHash": "0000block79", "timestamp": 1699999940000}},
			})
		case r.URL.Path == "/wallet/getblockbynum":
			var req struct{ Num uint64 }
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.Num == 0 {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"blockID":      genHash,
					"block_header": map[string]any{"raw_data": map[string]any{"number": 0, "timestamp": 0}},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"blockID":      "0000block80",
				"block_header": map[string]any{"raw_data": map[string]any{"number": req.Num, "parentHash": "0000block79", "timestamp": 1700000000000}},
				"transactions": []map[string]any{
					{
						"txID": "tx_trx_ok",
						"ret":  []map[string]any{{"contractRet": "SUCCESS"}},
						"raw_data": map[string]any{"contract": []map[string]any{{
							"type":      "TransferContract",
							"parameter": map[string]any{"value": map[string]any{"amount": 2500000, "owner_address": aliceHex41, "to_address": bobHex41}},
						}}},
					},
					{
						"txID": "tx_trx_fail",
						"ret":  []map[string]any{{"contractRet": "REVERT"}},
						"raw_data": map[string]any{"contract": []map[string]any{{
							"type":      "TransferContract",
							"parameter": map[string]any{"value": map[string]any{"amount": 9999999, "owner_address": aliceHex41, "to_address": bobHex41}},
						}}},
					},
				},
			})
		case r.URL.Path == "/wallet/gettransactioninfobyblocknum":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"id": "tx_trc20_ok", "blockNumber": 80, "receipt": map[string]any{"result": "SUCCESS"},
					"log": []map[string]any{{
						"address": tokHex20,
						"topics": []string{
							trondeco.TopicTRC20Transfer,
							"000000000000000000000000" + strings.TrimPrefix(aliceHex41, "41"),
							"000000000000000000000000" + strings.TrimPrefix(bobHex41, "41"),
						},
						"data": "00000000000000000000000000000000000000000000000000000000000f4240",
					}},
				},
				{
					"id": "tx_trc20_fail", "blockNumber": 80, "receipt": map[string]any{"result": "OUT_OF_ENERGY"},
					"log": []map[string]any{{
						"address": tokHex20,
						"topics": []string{
							trondeco.TopicTRC20Transfer,
							"000000000000000000000000" + strings.TrimPrefix(aliceHex41, "41"),
							"000000000000000000000000" + blackHex20,
						},
						"data": "0000000000000000000000000000000000000000000000000000000000000001",
					}},
				},
			})
		case r.URL.Path == "/wallet/gettransactioninfobyid":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "tx_tg_1", "blockNumber": 77})
		case strings.HasSuffix(r.URL.Path, "/transactions/trc20"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{{
					"transaction_id": "tx_tg_1", "block_timestamp": 1700000000000,
					"from": aliceB58, "to": bobB58, "value": "1000000", "type": "Transfer",
					"token_info": map[string]any{"symbol": "USDT", "address": tokB58, "decimals": 6},
				}},
				"meta": map[string]any{"fingerprint": ""},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cli, err := tronclient.NewClient(srv.URL, tronclient.Options{
		Network: "tron-nile", APIKey: "test-key", RPCTimeout: 5 * time.Second, MaxRetries: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()

	ident, err := cli.NetworkIdentity(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if ident.ChainType != model.ChainTypeTRON || ident.NativeChainID != "0xcd8690dc" || ident.GenesisHash != genHash {
		t.Fatalf("unexpected identity: %+v", ident)
	}
	if seenAPIKey != "test-key" {
		t.Fatalf("expected TRON-PRO-API-KEY header to be forwarded, got %q", seenAPIKey)
	}

	pol := tronfinality.NewTRONFinalityPolicy(tronfinality.PolicyOptions{UseFinalizedHead: true})
	safe, err := pol.SafeHead(ctx, cli)
	if err != nil || safe != 80 {
		t.Fatalf("expected solidified safe head 80, got %d err=%v", safe, err)
	}

	pl := tronplanner.NewTRONPlanner()
	plan, err := pl.BuildPlan(ctx, nil, 80, 80)
	if err != nil {
		t.Fatal(err)
	}
	sc := tronscanner.NewTRONScanner(cli, tronscanner.Options{ChainNetworkID: 2})
	blocks, err := sc.FetchBlocks(ctx, 80, 80)
	if err != nil || len(blocks) != 1 || blocks[0].Timestamp != 1700000000 {
		t.Fatalf("unexpected blocks: %+v err=%v", blocks, err)
	}
	events, err := sc.FetchEvents(ctx, plan)
	if err != nil || len(events) != 2 {
		t.Fatalf("expected 2 successful events (1 TRX + 1 TRC20), got %d err=%v", len(events), err)
	}

	trc20Dec := trondeco.NewTRC20TransferDecoder()
	trxDec := trondeco.NewTRXTransferDecoder()
	var gotTRX, gotTRC20 *model.DecodedTransfer
	for i := range events {
		switch events[i].TopicOrType {
		case trondeco.TopicNativeTRX:
			recs, err := trxDec.Decode(ctx, &events[i])
			if err != nil || len(recs) != 1 {
				t.Fatalf("trx decode failed: %+v err=%v", recs, err)
			}
			gotTRX = recs[0].Transfer
		case trondeco.TopicTRC20Transfer:
			recs, err := trc20Dec.Decode(ctx, &events[i])
			if err != nil || len(recs) != 1 {
				t.Fatalf("trc20 decode failed: %+v err=%v", recs, err)
			}
			gotTRC20 = recs[0].Transfer
		}
	}
	if gotTRX == nil || gotTRX.FromAddress != aliceB58 || gotTRX.ToAddress != bobB58 || gotTRX.Amount.Cmp(big.NewInt(2500000)) != 0 || gotTRX.TokenAddress != model.NativeTokenAddress {
		t.Fatalf("unexpected TRX transfer: %+v", gotTRX)
	}
	if gotTRC20 == nil || gotTRC20.TokenAddress != tokB58 || gotTRC20.FromAddress != aliceB58 || gotTRC20.ToAddress != bobB58 || gotTRC20.Amount.Cmp(big.NewInt(1000000)) != 0 {
		t.Fatalf("unexpected TRC20 transfer: %+v", gotTRC20)
	}

	// 验证跨任务扇出时，无关事件必须被静默跳过 (nil, nil) 而不能报错阻断整批。
	// Verify unrelated event types are silently skipped (nil, nil) during multi-task fan-out.
	for i := range events {
		if _, err := trc20Dec.Decode(ctx, &events[i]); err != nil {
			t.Fatalf("trc20 decoder must skip non-trc20 events cleanly: %v", err)
		}
		if _, err := trxDec.Decode(ctx, &events[i]); err != nil {
			t.Fatalf("trx decoder must skip non-trx events cleanly: %v", err)
		}
	}

	// 验证 TronGrid 插件与 BlockHeightResolver 正常补齐 TRC-20 blockHeight。
	// Verify TronGrid provider populates blockHeight via BlockHeightResolver.
	tg := trongrid.NewClient(srv.URL, trongrid.Options{
		APIKey:      "test-key",
		MinInterval: time.Millisecond,
		BlockHeightResolver: func(ctx context.Context, txID string) (uint64, error) {
			info, err := cli.GetTransactionInfoByID(ctx, txID)
			return info.BlockNumber, err
		},
	})
	page, err := tg.FetchTransfers(ctx, backfill.HistoryQuery{FromAddr: aliceB58, Categories: []string{"trc20"}})
	if err != nil || len(page.Transfers) != 1 || page.Transfers[0].BlockHeight != 77 || page.Transfers[0].From != aliceB58 {
		t.Fatalf("unexpected trongrid page: %+v err=%v", page, err)
	}
}
