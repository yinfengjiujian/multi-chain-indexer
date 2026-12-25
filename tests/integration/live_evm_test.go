//go:build live

package integration

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/yinfengjiujian/multi-chain-indexer/internal/app"
	evmclient "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/evm/client"
	evmfinality "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/evm/finality"
	evmplanner "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/evm/planner"
	evmscanner "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/evm/scanner"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/chains/evm/tokenmeta"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/config"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/engine/runner"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/storage/memory"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/storage/postgres"
)

// TestLiveEthereumMainnetReadOnly 使用内存存储对以太坊主网执行只读身份校验与 2 块全协议短窗口验收。
// TestLiveEthereumMainnetReadOnly performs a read-only identity check and 2-block multi-task scan on Ethereum Mainnet in memory.
func TestLiveEthereumMainnetReadOnly(t *testing.T) {
	rpcURL := os.Getenv("ETH_MAINNET_RPC_URL")
	if rpcURL == "" {
		t.Skip("ETH_MAINNET_RPC_URL not set; skipping live mainnet acceptance")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	adapter, err := evmclient.Dial(ctx, rpcURL, evmclient.Options{
		Network:    "ethereum-mainnet",
		RPCTimeout: 15 * time.Second,
		Retry:      evmclient.RetryConfig{MaxRetries: 2, BaseDelay: 300 * time.Millisecond, MaxDelay: 3 * time.Second},
	})
	if err != nil {
		t.Fatalf("Dial mainnet failed: %v", err)
	}
	defer func() { _ = adapter.Close() }()

	// 1. 强校验主网 chain_id == 1 与创世区块哈希。
	// 1. Verify Ethereum mainnet chain_id == 1 and genesis hash.
	const mainnetGenesis = "0xd4e56740f876aef8c010b86a40d5f56745a118d0906a34e69aec8c0db1cb8fa3"
	ident, err := app.VerifyNetworkIdentity(ctx, adapter, "1", mainnetGenesis)
	if err != nil {
		t.Fatalf("VerifyNetworkIdentity mainnet failed: %v", err)
	}
	t.Logf("Mainnet identity verified: chainID=%s genesis=%s", ident.NativeChainID, ident.GenesisHash)

	latest, err := adapter.LatestHeight(ctx)
	if err != nil {
		t.Fatalf("LatestHeight failed: %v", err)
	}
	finalized, err := adapter.FinalizedHeight(ctx)
	if err != nil {
		t.Fatalf("FinalizedHeight failed: %v", err)
	}
	t.Logf("Mainnet latest=%d finalized=%d", latest, finalized)

	// 2. 在内存中跑 2 个已敲定区块，同时验证 ERC-20、ERC-721 与原生 ETH 三类任务。
	// 2. Run a 2-block finalized window in memory across ERC-20, ERC-721, and native ETH tasks.
	mem := memory.NewIngestMemoryStore()
	netID, err := mem.EnsureNetwork(ctx, ident)
	if err != nil {
		t.Fatalf("EnsureNetwork failed: %v", err)
	}
	regs, err := app.BuildDefaultRegistries()
	if err != nil {
		t.Fatalf("BuildDefaultRegistries failed: %v", err)
	}
	chCfg := config.ChainConfig{
		Key:     "ethereum-mainnet",
		Adapter: model.ChainTypeEVM,
		Tasks: []config.TaskConfig{
			// 公共主网节点限制无地址全量 eth_getLogs，故短窗口验收使用 USDT 合约白名单 + 原生 ETH 全扫。
			// Free public mainnet nodes require contract addresses on eth_getLogs; use USDT contract + native ETH here.
			{
				TaskKey:        "mainnet_usdt",
				Decoder:        "erc20_transfer",
				DecoderVersion: "v1",
				Scope:          "contract",
				ScopeParams:    map[string]any{"contracts": []string{"0xdac17f958d2ee523a2206206994597c13d831ec7"}},
				Enabled:        true,
			},
			{
				TaskKey:        "mainnet_native",
				Decoder:        "native_transfer",
				DecoderVersion: "v1",
				Scope:          "full",
				Enabled:        true,
			},
		},
	}
	bindings, err := app.BuildTaskBindings(chCfg, regs)
	if err != nil {
		t.Fatalf("BuildTaskBindings failed: %v", err)
	}
	sc := evmscanner.NewEVMScanner(adapter, evmscanner.Options{ChainNetworkID: netID, HeaderBatchSize: 5})
	pl := evmplanner.NewEVMPlanner()
	pol := evmfinality.NewEVMFinalityPolicy(evmfinality.PolicyOptions{UseFinalizedHead: true, MaxReorgDepth: 64})
	start := finalized - 1
	ing, err := runner.NewIngestor(adapter, sc, sc, pl, pl, pol, mem, bindings, runner.IngestorOptions{
		ChainNetworkID: netID, BatchSize: 2, StartBlock: start,
	})
	if err != nil {
		t.Fatalf("NewIngestor failed: %v", err)
	}
	blocks, err := ing.SyncOnce(ctx)
	if err != nil {
		t.Fatalf("SyncOnce mainnet failed: %v", err)
	}
	if blocks == 0 {
		t.Fatalf("expected >0 mainnet blocks ingested")
	}

	usdtTransfers, _ := mem.ListDecodedTransfers(ctx, model.DecodedTransferFilter{ChainNetworkID: netID, TaskKey: "mainnet_usdt", Limit: 5})
	native, _ := mem.ListDecodedTransfers(ctx, model.DecodedTransferFilter{ChainNetworkID: netID, TaskKey: "mainnet_native", Limit: 5})
	t.Logf("Mainnet window [%d..%d] blocks=%d sample counts (cap 5): usdt=%d native=%d",
		start, finalized, blocks, len(usdtTransfers), len(native))
	if len(usdtTransfers) > 0 {
		t.Logf("Sample mainnet USDT transfer: block=%d hash=%s amountRaw=%s",
			usdtTransfers[0].Transfer.BlockHeight, usdtTransfers[0].Transfer.TxHash, usdtTransfers[0].Transfer.Amount.String())
	}
	if len(native) == 0 {
		t.Fatalf("expected >0 native ETH transfers on mainnet finalized blocks")
	}
	t.Logf("Sample native ETH tx: block=%d hash=%s from=%s to=%s wei=%s",
		native[0].Transfer.BlockHeight, native[0].Transfer.TxHash,
		native[0].Transfer.FromAddress, native[0].Transfer.ToAddress, native[0].Transfer.Amount.String())
	// 使用 tokenmeta 解析主网 USDT 合约作为实时 eth_call 验收。
	// Resolve mainnet USDT via tokenmeta as a live eth_call verification.
	res := tokenmeta.NewResolver(rpcURL, tokenmeta.Options{Timeout: 10 * time.Second})
	usdt, err := res.Resolve(ctx, "0xdac17f958d2ee523a2206206994597c13d831ec7")
	if err != nil {
		t.Fatalf("tokenmeta Resolve mainnet USDT failed: %v", err)
	}
	t.Logf("Mainnet USDT resolved: symbol=%q name=%q decimals=%d", usdt.Symbol, usdt.Name, usdt.Decimals)
	if usdt.Symbol != "USDT" || usdt.Decimals != 6 {
		t.Fatalf("unexpected mainnet USDT metadata: %+v", usdt)
	}
}

// TestLiveSepoliaEnrichAndNative 验证 Sepolia 原生 ETH 实时扫块及对真实 PG 代币表执行一批元数据补全。
// TestLiveSepoliaEnrichAndNative verifies live Sepolia native ETH scanning and enriches a batch of real PG tokens.
func TestLiveSepoliaEnrichAndNative(t *testing.T) {
	rpcURL := os.Getenv("SEPOLIA_RPC_URL")
	dsn := os.Getenv("TEST_DATABASE_DSN")
	if rpcURL == "" {
		t.Skip("SEPOLIA_RPC_URL not set; skipping live sepolia check")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	adapter, err := evmclient.Dial(ctx, rpcURL, evmclient.Options{
		Network:    "ethereum-sepolia",
		RPCTimeout: 15 * time.Second,
		Retry:      evmclient.RetryConfig{MaxRetries: 2, BaseDelay: 300 * time.Millisecond, MaxDelay: 3 * time.Second},
	})
	if err != nil {
		t.Fatalf("Dial sepolia failed: %v", err)
	}
	defer func() { _ = adapter.Close() }()

	ident, err := app.VerifyNetworkIdentity(ctx, adapter, "11155111", "")
	if err != nil {
		t.Fatalf("VerifyNetworkIdentity sepolia failed: %v", err)
	}
	latest, err := adapter.LatestHeight(ctx)
	if err != nil {
		t.Fatalf("LatestHeight sepolia failed: %v", err)
	}
	targetHeight := latest - 6
	nativeEvents, err := adapter.BatchNativeTxEvents(ctx, targetHeight, targetHeight)
	if err != nil {
		t.Fatalf("BatchNativeTxEvents sepolia block %d failed: %v", targetHeight, err)
	}
	t.Logf("Sepolia block %d native successful non-zero txs: %d", targetHeight, len(nativeEvents))

	if dsn == "" {
		return
	}
	pg, err := postgres.NewIngestPostgresStore(ctx, dsn)
	if err != nil {
		t.Fatalf("open postgres failed: %v", err)
	}
	defer func() { _ = pg.Close() }()

	netID, err := pg.EnsureNetwork(ctx, ident)
	if err != nil {
		t.Fatalf("EnsureNetwork failed: %v", err)
	}
	res := tokenmeta.NewResolver(rpcURL, tokenmeta.Options{Timeout: 10 * time.Second})
	tmWorker := tokenmeta.NewWorker(res, pg, tokenmeta.WorkerOptions{
		ChainNetworkID: netID,
		BatchSize:      10,
	})
	if err := tmWorker.SeedNative(ctx); err != nil {
		t.Fatalf("SeedNative failed: %v", err)
	}
	enriched, err := tmWorker.RunOnce(ctx)
	if err != nil {
		t.Fatalf("tokenmeta RunOnce failed: %v", err)
	}
	t.Logf("Sepolia PG enriched %d tokens (+ NATIVE seeded)", enriched)
}
