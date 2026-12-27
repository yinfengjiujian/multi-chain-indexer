//go:build live

package solana_test

import (
	"context"
	"testing"
	"time"

	solclient "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/solana/client"
	soldecoder "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/solana/decoder"
	solfinality "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/solana/finality"
	solplanner "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/solana/planner"
	solscanner "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/solana/scanner"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/engine/runner"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/engine/scope"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/storage/memory"
)

// TestSolanaDevnetLiveIngest 只读连接 Solana Devnet 公共节点验证真实创世校验、v1 区块拉取、扇出解码与内存入库。
// TestSolanaDevnetLiveIngest validates genesis check, v1 block fetch, fan-out decoding, and memory commit on Solana Devnet.
func TestSolanaDevnetLiveIngest(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	cli, err := solclient.NewClient("https://api.devnet.solana.com", solclient.Options{
		Network:    "solana-devnet",
		Commitment: solclient.CommitmentFinalized,
		RPCTimeout: 20 * time.Second,
		MaxRetries: 3,
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer func() { _ = cli.Close() }()

	ident, err := cli.NetworkIdentity(ctx)
	if err != nil {
		t.Fatalf("NetworkIdentity: %v", err)
	}
	const wantDevnetGenesis = "EtWTRABZaYq6iMfeYKouRu166VU2xqa1wcaWoxPkrZBG"
	if ident.NativeChainID != wantDevnetGenesis {
		t.Fatalf("genesis mismatch: got %s want %s", ident.NativeChainID, wantDevnetGenesis)
	}

	head, err := cli.FinalizedHeight(ctx)
	if err != nil {
		t.Fatalf("FinalizedHeight: %v", err)
	}
	st := memory.NewIngestMemoryStore()
	netID, err := st.EnsureNetwork(ctx, ident)
	if err != nil {
		t.Fatalf("EnsureNetwork: %v", err)
	}
	sc := solscanner.NewSolanaScanner(cli, solscanner.Options{
		ChainNetworkID: netID,
		Finality:       model.FinalityFinalized,
	})
	pl := solplanner.NewSolanaPlanner()
	pol := solfinality.NewSolanaFinalityPolicy(solfinality.PolicyOptions{UseFinalizedHead: true, MaxReorgDepth: 64})
	tasks := []runner.TaskBinding{
		{TaskKey: "sol_dev_spl", StartBlock: head - 2, Scope: scope.NewFullScope(), Decoder: soldecoder.NewSPLTransferDecoder()},
		{TaskKey: "sol_dev_native", StartBlock: head - 2, Scope: scope.NewFullScope(), Decoder: soldecoder.NewSOLTransferDecoder()},
	}
	ing, err := runner.NewIngestor(cli, sc, sc, pl, pl, pol, st, tasks, runner.IngestorOptions{
		ChainNetworkID: netID,
		BatchSize:      3,
		StartBlock:     head - 2,
	})
	if err != nil {
		t.Fatalf("NewIngestor: %v", err)
	}
	blocks, err := ing.SyncOnce(ctx)
	if err != nil {
		t.Fatalf("SyncOnce: %v", err)
	}
	rows, err := st.ListDecodedTransfers(ctx, model.DecodedTransferFilter{ChainNetworkID: netID, Limit: 20})
	if err != nil {
		t.Fatalf("ListDecodedTransfers: %v", err)
	}
	t.Logf("LIVE_DEVNET_OK genesis=%s head=%d syncedBlocks=%d transfers=%d", ident.NativeChainID, head, blocks, len(rows))
	for i := 0; i < len(rows) && i < 3; i++ {
		tr := rows[i].Transfer
		t.Logf("  sample[%d] slot=%d type=%s token=%s from=%s to=%s amount=%s",
			i, tr.BlockHeight, tr.TransferType, tr.TokenAddress, tr.FromAddress, tr.ToAddress, tr.Amount)
	}
}
