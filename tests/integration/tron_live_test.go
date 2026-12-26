//go:build live

package integration

import (
	"context"
	"os"
	"testing"
	"time"

	tronclient "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/tron/client"
	trondeco "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/tron/decoder"
	tronfinality "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/tron/finality"
	tronplanner "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/tron/planner"
	tronscanner "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/tron/scanner"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
)

// TestTRONNileLiveReadOnly 对真实 TRON Nile 测试网执行只读验收（验证创世防混库、固化块与事件解码）。
// TestTRONNileLiveReadOnly performs a read-only smoke test against TRON Nile testnet.
func TestTRONNileLiveReadOnly(t *testing.T) {
	rpcURL := os.Getenv("TRON_NILE_RPC_URL")
	if rpcURL == "" {
		rpcURL = "https://nile.trongrid.io"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	cli, err := tronclient.NewClient(rpcURL, tronclient.Options{
		Network:    "tron-nile",
		APIKey:     os.Getenv("TRON_NILE_API_KEY"),
		RPCTimeout: 15 * time.Second,
		MaxRetries: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()

	ident, err := cli.NetworkIdentity(ctx)
	if err != nil {
		t.Fatalf("NetworkIdentity failed: %v", err)
	}
	if ident.NativeChainID != "0xcd8690dc" {
		t.Fatalf("unexpected Nile chain ID: %+v", ident)
	}
	t.Logf("Nile identity OK: chainID=%s genesis=%s", ident.NativeChainID, ident.GenesisHash)

	pol := tronfinality.NewTRONFinalityPolicy(tronfinality.PolicyOptions{UseFinalizedHead: true})
	safe, err := pol.SafeHead(ctx, cli)
	if err != nil || safe == 0 {
		t.Fatalf("SafeHead failed: safe=%d err=%v", safe, err)
	}
	t.Logf("Nile solidified safe head: %d", safe)

	fromH := safe - 2
	toH := safe
	sc := tronscanner.NewTRONScanner(cli, tronscanner.Options{ChainNetworkID: 99})
	blocks, err := sc.FetchBlocks(ctx, fromH, toH)
	if err != nil || len(blocks) != 3 {
		t.Fatalf("FetchBlocks [%d,%d] failed: len=%d err=%v", fromH, toH, len(blocks), err)
	}
	for i := 1; i < len(blocks); i++ {
		if !pol.VerifyContinuity(&blocks[i-1], &blocks[i]) {
			t.Fatalf("block continuity broken between %d and %d", blocks[i-1].Height, blocks[i].Height)
		}
	}

	pl := tronplanner.NewTRONPlanner()
	plan, err := pl.BuildPlan(ctx, nil, fromH, toH)
	if err != nil {
		t.Fatal(err)
	}
	events, err := sc.FetchEvents(ctx, plan)
	if err != nil {
		t.Fatalf("FetchEvents failed: %v", err)
	}
	trxDec := trondeco.NewTRXTransferDecoder()
	trc20Dec := trondeco.NewTRC20TransferDecoder()
	var trxCount, trc20Count int
	for i := range events {
		switch events[i].TopicOrType {
		case trondeco.TopicNativeTRX:
			recs, err := trxDec.Decode(ctx, &events[i])
			if err != nil {
				t.Fatalf("TRX decode error: %v", err)
			}
			for _, r := range recs {
				if r.Transfer != nil && r.Transfer.TransferType == model.TransferTypeNative {
					trxCount++
				}
			}
		case trondeco.TopicTRC20Transfer:
			recs, err := trc20Dec.Decode(ctx, &events[i])
			if err != nil {
				t.Fatalf("TRC20 decode error: %v", err)
			}
			for _, r := range recs {
				if r.Transfer != nil && r.Transfer.TransferType == model.TransferTypeToken {
					trc20Count++
				}
			}
		}
	}
	t.Logf("Nile live window [%d..%d] OK: blocks=%d rawEvents=%d trx=%d trc20=%d",
		fromH, toH, len(blocks), len(events), trxCount, trc20Count)
}
