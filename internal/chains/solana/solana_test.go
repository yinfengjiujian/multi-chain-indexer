package solana_test

import (
	"context"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	solclient "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/solana/client"
	soldecoder "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/solana/decoder"
	solfinality "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/solana/finality"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/chains/solana/helius"
	solplanner "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/solana/planner"
	solscanner "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/solana/scanner"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/engine/backfill"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/engine/runner"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/engine/scope"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/storage/memory"
)

const (
	testGenesis  = "EtWTRABZaYq6iMfeYKouRu166VU2xqa1wcaWoxPkrZBG"
	testUSDCMint = "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v"
	testAlice    = "7xKXtg2CW87d97TXJSDpbD5jBkheTqA83TZRuJosgAsU"
	testBob      = "9WzDXwBbmkg8ZTbNMqUxvQRAyrZzDsGYdLVL9zYtAWWM"
)

// TestSolanaClientRetryAndSkippedSlot 验证 429 退避重试、创世防混库校验与跳块识别。
// TestSolanaClientRetryAndSkippedSlot verifies 429 retries, genesis identity, and skipped-slot handling.
func TestSolanaClientRetryAndSkippedSlot(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		method, _ := req["method"].(string)
		if method == "getGenesisHash" {
			if attempts.Add(1) == 1 {
				w.Header().Set("Retry-After", "0")
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":"` + testGenesis + `"}`))
			return
		}
		if method == "getBlock" {
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"error":{"code":-32007,"message":"Slot skipped"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":null}`))
	}))
	defer srv.Close()

	cli, err := solclient.NewClient(srv.URL, solclient.Options{
		Network:     "solana-devnet",
		Commitment:  solclient.CommitmentFinalized,
		MaxRetries:  2,
		BaseDelay:   10 * time.Millisecond,
		MinInterval: -1,
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	ident, err := cli.NetworkIdentity(context.Background())
	if err != nil {
		t.Fatalf("NetworkIdentity: %v", err)
	}
	if ident.NativeChainID != testGenesis || ident.ChainType != model.ChainTypeSolana {
		t.Fatalf("unexpected identity: %+v", ident)
	}
	if _, err := cli.GetBlock(context.Background(), 123); err == nil {
		t.Fatalf("expected ErrSlotSkipped")
	}
}

// TestSolanaEndToEndFanOutAndFailureFilter 验证多任务扇出（顶层 SOL + CPI 内部 SPL）、失败交易过滤与 Base58 大小写保留。
// TestSolanaEndToEndFanOutAndFailureFilter verifies single-fetch fan-out across outer SOL and inner SPL transfers.
func TestSolanaEndToEndFanOutAndFailureFilter(t *testing.T) {
	ts := int64(1735000000)
	mockBlock := solclient.Block{
		Slot:              102,
		Blockhash:         "BlkHash102CaseSensitive",
		PreviousBlockhash: "BlkHash100CaseSensitive",
		ParentSlot:        100,
		BlockTime:         &ts,
		Transactions: []solclient.BlockTransaction{
			{
				Transaction: solclient.ParsedTransaction{
					Signatures: []string{"SigSuccess1"},
					Message: solclient.ParsedMessage{
						Instructions: []solclient.Instruction{
							{
								Program:   "system",
								ProgramID: solscanner.SystemProgramID,
								Parsed:    json.RawMessage(`{"type":"transfer","info":{"source":"` + testAlice + `","destination":"` + testBob + `","lamports":9007199254740993}}`),
							},
						},
					},
				},
				Meta: &solclient.TransactionMeta{
					Err: nil,
					InnerInstructions: []solclient.InnerInstructionGroup{
						{
							Index: 0,
							Instructions: []solclient.Instruction{
								{
									Program:   "spl-token",
									ProgramID: solscanner.TokenProgramID,
									Parsed:    json.RawMessage(`{"type":"transferChecked","info":{"source":"` + testAlice + `","destination":"` + testBob + `","mint":"` + testUSDCMint + `","tokenAmount":{"amount":"2500000"}}}`),
								},
							},
						},
					},
				},
			},
			{
				// 失败交易必须被严格过滤。
				// Failed transaction must be strictly filtered out.
				Transaction: solclient.ParsedTransaction{
					Signatures: []string{"SigFailed2"},
					Message: solclient.ParsedMessage{
						Instructions: []solclient.Instruction{
							{
								Program:   "system",
								ProgramID: solscanner.SystemProgramID,
								Parsed:    json.RawMessage(`{"type":"transfer","info":{"source":"` + testAlice + `","destination":"` + testBob + `","lamports":999}}`),
							},
						},
					},
				},
				Meta: &solclient.TransactionMeta{Err: map[string]any{"InstructionError": []any{0, "Custom"}}},
			},
		},
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		switch req["method"] {
		case "getSlot":
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":105}`))
		case "getBlocks":
			// 模拟跳块 101 被跳过，只返回 102。
			// Simulate skipped slot 101 returning only 102.
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":[102]}`))
		case "getBlock":
			b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": mockBlock})
			_, _ = w.Write(b)
		}
	}))
	defer srv.Close()

	cli, _ := solclient.NewClient(srv.URL, solclient.Options{Network: "solana-devnet", MinInterval: -1})
	sc := solscanner.NewSolanaScanner(cli, solscanner.Options{ChainNetworkID: 1, Finality: model.FinalityFinalized})
	pl := solplanner.NewSolanaPlanner()
	pol := solfinality.NewSolanaFinalityPolicy(solfinality.PolicyOptions{UseFinalizedHead: true, MaxReorgDepth: 64})
	st := memory.NewIngestMemoryStore()
	netID, _ := st.EnsureNetwork(context.Background(), model.NetworkIdentity{
		ChainType: model.ChainTypeSolana, Network: "solana-devnet", NativeChainID: testGenesis, GenesisHash: testGenesis,
	})
	sc = solscanner.NewSolanaScanner(cli, solscanner.Options{ChainNetworkID: netID, Finality: model.FinalityFinalized})

	tasks := []runner.TaskBinding{
		{TaskKey: "sol_spl_all", StartBlock: 100, Scope: scope.NewFullScope(), Decoder: soldecoder.NewSPLTransferDecoder()},
		{TaskKey: "sol_native_all", StartBlock: 100, Scope: scope.NewFullScope(), Decoder: soldecoder.NewSOLTransferDecoder()},
	}
	ing, err := runner.NewIngestor(cli, sc, sc, pl, pl, pol, st, tasks, runner.IngestorOptions{
		ChainNetworkID: netID, BatchSize: 10, StartBlock: 100,
	})
	if err != nil {
		t.Fatalf("NewIngestor: %v", err)
	}
	n, err := ing.SyncOnce(context.Background())
	if err != nil {
		t.Fatalf("SyncOnce: %v", err)
	}
	if n != 1 {
		t.Fatalf("expected 1 produced block, got %d", n)
	}
	rows, err := st.ListDecodedTransfers(context.Background(), model.DecodedTransferFilter{ChainNetworkID: netID, Limit: 10})
	if err != nil {
		t.Fatalf("ListDecodedTransfers: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("expected 2 transfers (1 SOL + 1 SPL), got %d", len(rows))
	}
	var sawSOL, sawSPL bool
	for _, r := range rows {
		if r.Transfer.FromAddress != testAlice || r.Transfer.ToAddress != testBob {
			t.Fatalf("Base58 casing altered: %+v", r.Transfer)
		}
		if r.Transfer.TransferType == model.TransferTypeNative && r.Transfer.Amount.Cmp(big.NewInt(9007199254740993)) == 0 {
			sawSOL = true
		}
		if r.Transfer.TransferType == model.TransferTypeToken && r.Transfer.TokenAddress == testUSDCMint && r.Transfer.Amount.Cmp(big.NewInt(2500000)) == 0 && r.Transfer.EventIndex == "0:0" {
			sawSPL = true
		}
	}
	if !sawSOL || !sawSPL {
		t.Fatalf("missing expected transfers: sawSOL=%v sawSPL=%v", sawSOL, sawSPL)
	}
}

// TestPlainSPLTransferMint 验证普通 CPI 转账只从参与账户的余额解析 mint，并精确保留金额。
// TestPlainSPLTransferMint verifies plain CPI transfers use only participant balances and retain exact amounts.
func TestPlainSPLTransferMint(t *testing.T) {
	for _, tc := range []struct {
		name, pre, post, wantError string
	}{
		{"closed source", `[{"accountIndex":2,"mint":"MintA"}]`, `[]`, ""},
		{"created destination", `[]`, `[{"accountIndex":1,"mint":"MintA"}]`, ""},
		{"agree", `[{"accountIndex":2,"mint":"MintA"}]`, `[{"accountIndex":1,"mint":"MintA"}]`, ""},
		{"unrelated", `[{"accountIndex":0,"mint":"MintA"}]`, `[{"accountIndex":3,"mint":"MintA"}]`, "missing"},
		{"endpoints disagree", `[{"accountIndex":2,"mint":"MintA"}]`, `[{"accountIndex":1,"mint":"Minta"}]`, "conflicting"},
		{"source changed", `[{"accountIndex":2,"mint":"MintB"}]`, `[{"accountIndex":2,"mint":"MintA"}]`, "conflicting"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct{ Method string }
				_ = json.NewDecoder(r.Body).Decode(&req)
				if req.Method == "getBlocks" {
					_, _ = w.Write([]byte(`{"result":[42]}`))
					return
				}
				_, _ = w.Write([]byte(`{"result":{"transactions":[{
					"transaction":{"signatures":["Sig"],"message":{"accountKeys":[{"pubkey":"payer"},{"pubkey":"dst"},{"pubkey":"src","source":"lookupTable"}]}},
					"meta":{"preTokenBalances":` + tc.pre + `,"postTokenBalances":` + tc.post + `,"innerInstructions":[{"index":0,"instructions":[{
						"programId":"` + solscanner.Token2022ProgramID + `","parsed":{"type":"transfer","info":{"source":"src","destination":"dst","amount":18446744073709551615}}
					}]}]}}]}}`))
			}))
			defer srv.Close()
			cli, _ := solclient.NewClient(srv.URL, solclient.Options{MinInterval: -1})
			sc := solscanner.NewSolanaScanner(cli, solscanner.Options{})
			events, err := sc.FetchEvents(context.Background(), model.QueryPlan{FromHeight: 42, ToHeight: 42, Contracts: []string{"MintA"}})
			if tc.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantError) || len(events) != 0 {
					t.Fatalf("expected %s mint error and no events, got %v, %v", tc.wantError, events, err)
				}
				return
			}
			if err != nil || len(events) != 1 || events[0].ContractAddr != "MintA" {
				t.Fatalf("expected one MintA event: %v, %v", events, err)
			}
			p := events[0].Payload.(*soldecoder.SPLTransferPayload)
			if p.Mint != "MintA" || p.Amount.String() != "18446744073709551615" {
				t.Fatalf("unexpected payload: %+v", p)
			}
		})
	}
}

// TestHeliusHistoryProvider 验证 Helius 增强交易解析原生 SOL 与 SPL 历史转账。
// TestHeliusHistoryProvider verifies Helius history parsing for native SOL and SPL transfers.
func TestHeliusHistoryProvider(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{
			"signature":"SigHist1",
			"slot":200,
			"timestamp":1735000100,
			"nativeTransfers":[{"fromUserAccount":"` + testAlice + `","toUserAccount":"` + testBob + `","amount":1000000000}],
			"tokenTransfers":[{"fromUserAccount":"` + testAlice + `","toUserAccount":"` + testBob + `","mint":"` + testUSDCMint + `","tokenAmount":900719925474099312345678901e-11}]
		}]`))
	}))
	defer srv.Close()

	p, err := helius.NewProvider(helius.Options{BaseURL: srv.URL, APIKey: "demo-key"})
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	page, err := p.FetchTransfers(context.Background(), backfill.HistoryQuery{FromAddr: testAlice})
	if err != nil {
		t.Fatalf("FetchTransfers: %v", err)
	}
	if len(page.Transfers) != 2 {
		t.Fatalf("expected 2 transfers, got %d", len(page.Transfers))
	}
	if page.Transfers[0].AmountRaw != "1000000000" || page.Transfers[1].AmountRaw != "9007199254740993.12345678901" {
		t.Fatalf("unexpected amounts: %+v", page.Transfers)
	}
}
