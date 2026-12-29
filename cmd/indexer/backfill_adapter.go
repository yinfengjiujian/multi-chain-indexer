package main

import (
	"context"
	"os"
	"strings"
	"time"

	"github.com/yinfengjiujian/multi-chain-indexer/internal/chains/evm/alchemy"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/chains/evm/blocktime"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/chains/evm/decoder"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/chains/evm/mapper"
	evmscanner "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/evm/scanner"
	solclient "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/solana/client"
	soldeco "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/solana/decoder"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/chains/solana/helius"
	solscanner "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/solana/scanner"
	tronclient "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/tron/client"
	trondeco "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/tron/decoder"
	tronscanner "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/tron/scanner"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/chains/tron/trongrid"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/engine/backfill"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/engine/scope"
)

// historyRPCClient 抽象历史回填适配器所需的最小 EVM RPC 能力（兼容单节点 EVMClient 与主备 FailoverClient）。
// historyRPCClient abstracts the minimal EVM RPC methods needed by backfill (satisfied by EVMClient and FailoverClient).
type historyRPCClient interface {
	LatestHeight(ctx context.Context) (uint64, error)
	BatchHeaders(ctx context.Context, fromHeight, toHeight uint64) ([]model.RawBlock, error)
}

// evmRPCHistoryAdapter 将 EVM RPC 客户端与 EVMScanner 适配为 backfill.RPCHistoryScanner 接口。
// evmRPCHistoryAdapter adapts an EVM RPC client and EVMScanner to backfill.RPCHistoryScanner.
type evmRPCHistoryAdapter struct {
	// 底层 EVM RPC 客户端（查最新块高与时间戳二分）。
	// Underlying EVM RPC client.
	client historyRPCClient
	// EVM 扫描器（带批量拉头、二分拆批与按需原生扫块）。
	// EVM block/event scanner.
	scanner *evmscanner.EVMScanner
	// ERC-20 解码器。
	// ERC-20 decoder.
	erc20 *decoder.ERC20TransferDecoder
	// ERC-721 解码器。
	// ERC-721 decoder.
	erc721 *decoder.ERC721TransferDecoder
	// 原生 ETH 解码器。
	// Native ETH decoder.
	native *decoder.NativeTransferDecoder
}

// newEVMRPCHistoryAdapter 创建标准 RPC 历史补扫适配器。
// newEVMRPCHistoryAdapter creates a new standard RPC history adapter.
func newEVMRPCHistoryAdapter(client historyRPCClient, scanner *evmscanner.EVMScanner) *evmRPCHistoryAdapter {
	return &evmRPCHistoryAdapter{
		client:  client,
		scanner: scanner,
		erc20:   decoder.NewERC20TransferDecoder(),
		erc721:  decoder.NewERC721TransferDecoder(),
		native:  decoder.NewNativeTransferDecoder(),
	}
}

// LatestHeight 返回当前最新区块高度。
// LatestHeight returns the chain tip height.
func (a *evmRPCHistoryAdapter) LatestHeight(ctx context.Context) (uint64, error) {
	return a.client.LatestHeight(ctx)
}

// ResolveTimeRange 通过二分查找将起止 Unix 秒换算为区块高度区间。
// ResolveTimeRange binary-searches block heights for the requested Unix timestamp window.
func (a *evmRPCHistoryAdapter) ResolveTimeRange(ctx context.Context, head uint64, fromUnix, toUnix int64) (uint64, uint64, error) {
	return blocktime.ResolveRange(ctx, a.client, head, fromUnix, toUnix)
}

// FetchBlocks 批量获取指定区间的真实规范区块头。
// FetchBlocks fetches canonical block headers over [fromHeight, toHeight].
func (a *evmRPCHistoryAdapter) FetchBlocks(ctx context.Context, fromHeight, toHeight uint64) ([]model.RawBlock, error) {
	return a.scanner.FetchBlocks(ctx, fromHeight, toHeight)
}

// ScanRange 按目标地址与资产类别扫描指定区间并返回标准化转账记录。
// ScanRange fetches and decodes events matching addresses and categories within [fromHeight, toHeight].
func (a *evmRPCHistoryAdapter) ScanRange(ctx context.Context, fromHeight, toHeight uint64, addresses, categories []string) ([]model.DecodedRecord, error) {
	wantERC20, wantERC721, wantNative := parseBackfillCategories(categories)
	var topics []string
	if wantNative {
		topics = append(topics, decoder.TopicNativeTransfer)
	}
	if wantERC20 || wantERC721 {
		topics = append(topics, strings.ToLower(mapper.TransferEventTopic.Hex()))
	}
	if len(topics) == 0 {
		return nil, nil
	}

	rawEvents, err := a.scanner.FetchEvents(ctx, model.QueryPlan{
		FromHeight:    fromHeight,
		ToHeight:      toHeight,
		FullScan:      true,
		TopicsOrTypes: topics,
	})
	if err != nil {
		return nil, err
	}

	addrScope := scope.NewAddressScope(addresses)
	var records []model.DecodedRecord
	for i := range rawEvents {
		ev := &rawEvents[i]
		ok, err := addrScope.Match(ctx, ev)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		if wantNative && ev.TopicOrType == decoder.TopicNativeTransfer {
			recs, err := a.native.Decode(ctx, ev)
			if err != nil {
				return nil, err
			}
			records = append(records, recs...)
			continue
		}
		if wantERC20 {
			recs, err := a.erc20.Decode(ctx, ev)
			if err != nil {
				return nil, err
			}
			records = append(records, recs...)
		}
		if wantERC721 {
			recs, err := a.erc721.Decode(ctx, ev)
			if err != nil {
				return nil, err
			}
			records = append(records, recs...)
		}
	}
	return records, nil
}

// alchemyHistoryProvider 将 chains/evm/alchemy.Client 适配为跨链 backfill.HistoryProvider 插件。
// alchemyHistoryProvider adapts alchemy.Client to the chain-agnostic backfill.HistoryProvider contract.
type alchemyHistoryProvider struct {
	// 底层 Alchemy 限速客户端。
	// Rate-limited Alchemy API client.
	client *alchemy.Client
}

// Name 返回插件名称 "alchemy"。
// Name returns the provider key "alchemy".
func (a alchemyHistoryProvider) Name() string { return string(model.BackfillModeAlchemy) }

// ChainType 返回所属链家族 evm。
// ChainType returns evm.
func (a alchemyHistoryProvider) ChainType() model.ChainType { return model.ChainTypeEVM }

// FetchTransfers 调用 alchemy_getAssetTransfers 并转换为跨链 HistoryPage 结构。
// FetchTransfers fetches one page from Alchemy and converts it into backfill.HistoryPage.
func (a alchemyHistoryProvider) FetchTransfers(ctx context.Context, q backfill.HistoryQuery) (backfill.HistoryPage, error) {
	page, err := a.client.GetAssetTransfers(ctx, alchemy.TransferQuery{
		FromBlock:   q.FromBlock,
		ToBlock:     q.ToBlock,
		FromAddress: q.FromAddr,
		ToAddress:   q.ToAddr,
		Categories:  q.Categories,
		PageKey:     q.PageKey,
	})
	if err != nil {
		return backfill.HistoryPage{}, err
	}
	items := make([]backfill.HistoryTransfer, 0, len(page.Transfers))
	for _, tr := range page.Transfers {
		raw := "0"
		if tr.Amount != nil {
			raw = tr.Amount.String()
		}
		items = append(items, backfill.HistoryTransfer{
			BlockHeight:  tr.BlockHeight,
			TxHash:       tr.TxHash,
			EventIndex:   tr.EventIndex,
			From:         tr.From,
			To:           tr.To,
			Category:     tr.Category,
			TokenAddress: tr.TokenAddress,
			Symbol:       tr.Symbol,
			Decimals:     tr.Decimals,
			AmountRaw:    raw,
			Timestamp:    tr.Timestamp,
		})
	}
	return backfill.HistoryPage{Transfers: items, PageKey: page.PageKey}, nil
}

// resolveAlchemyURL 从环境变量严格按网络读取对应的 Alchemy RPC URL（绝不做跨网兜底，也不打印或返回给前端）。
// resolveAlchemyURL resolves the network-specific Alchemy RPC URL from env vars without cross-network fallback.
func resolveAlchemyURL(network string) string {
	upper := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(network), "-", "_"))
	var candidates []string
	if strings.Contains(upper, "SEPOLIA") {
		candidates = append(candidates, "ALCHEMY_SEPOLIA_RPC_URL")
	} else if strings.Contains(upper, "MAINNET") {
		candidates = append(candidates, "ALCHEMY_MAINNET_RPC_URL")
	} else {
		candidates = append(candidates, "ALCHEMY_"+upper+"_RPC_URL")
	}
	for _, key := range candidates {
		if val := strings.TrimSpace(os.Getenv(key)); val != "" {
			return val
		}
	}
	return ""
}

// buildHistoryProviders 为指定网络构建可插拔的历史 API 注册表（当前 EVM 仅挂载 alchemy；后续 TRON/Solana 挂载 trongrid/helius）。
// buildHistoryProviders constructs a HistoryProviderRegistry populated for the given network.
func buildHistoryProviders(network string, timeout time.Duration) *backfill.HistoryProviderRegistry {
	reg := backfill.NewHistoryProviderRegistry()
	if url := resolveAlchemyURL(network); url != "" {
		cli := alchemy.NewClient(url, alchemy.Options{
			Timeout:     timeout,
			MinInterval: 650 * time.Millisecond,
			MaxRetries:  3,
		})
		_ = reg.Register(alchemyHistoryProvider{client: cli})
	}
	return reg
}

// parseBackfillCategories 解析 rpc_range 任务勾选的资产类别。
// parseBackfillCategories parses category flags for rpc_range scans.
func parseBackfillCategories(cats []string) (erc20, erc721, native bool) {
	if len(cats) == 0 {
		return true, true, false
	}
	for _, raw := range cats {
		switch strings.ToLower(strings.TrimSpace(raw)) {
		case "erc20":
			erc20 = true
		case "erc721":
			erc721 = true
		case "native", "external":
			native = true
		}
	}
	return erc20, erc721, native
}

// tronRPCHistoryAdapter 将 TRON HTTP 客户端与 TRONScanner 适配为 backfill.RPCHistoryScanner。
// tronRPCHistoryAdapter adapts a TRON client and TRONScanner to backfill.RPCHistoryScanner.
type tronRPCHistoryAdapter struct {
	// 底层波场节点客户端。
	// Underlying TRON HTTP client.
	client *tronclient.Client
	// 波场区块与事件扫描器。
	// TRON block and event scanner.
	scanner *tronscanner.TRONScanner
	// TRC-20 解码器。
	// TRC-20 decoder.
	trc20 *trondeco.TRC20TransferDecoder
	// 原生 TRX 解码器。
	// Native TRX decoder.
	trx *trondeco.TRXTransferDecoder
}

// newTRONRPCHistoryAdapter 创建波场标准节点历史回填适配器。
// newTRONRPCHistoryAdapter constructs a TRON RPC backfill adapter.
func newTRONRPCHistoryAdapter(client *tronclient.Client, scanner *tronscanner.TRONScanner) *tronRPCHistoryAdapter {
	return &tronRPCHistoryAdapter{
		client:  client,
		scanner: scanner,
		trc20:   trondeco.NewTRC20TransferDecoder(),
		trx:     trondeco.NewTRXTransferDecoder(),
	}
}

// LatestHeight 返回当前波场最新区块高度。
// LatestHeight returns the latest TRON block height.
func (a *tronRPCHistoryAdapter) LatestHeight(ctx context.Context) (uint64, error) {
	return a.client.LatestHeight(ctx)
}

// ResolveTimeRange 复用二分查找将起止时间（Unix 秒）换算为波场区块高度区间。
// ResolveTimeRange binary-searches TRON block heights for the given Unix timestamp range.
func (a *tronRPCHistoryAdapter) ResolveTimeRange(ctx context.Context, head uint64, fromUnix, toUnix int64) (uint64, uint64, error) {
	return blocktime.ResolveRange(ctx, a.client, head, fromUnix, toUnix)
}

// FetchBlocks 批量获取指定区间的波场规范区块摘要。
// FetchBlocks fetches canonical TRON block summaries over [fromHeight, toHeight].
func (a *tronRPCHistoryAdapter) FetchBlocks(ctx context.Context, fromHeight, toHeight uint64) ([]model.RawBlock, error) {
	return a.scanner.FetchBlocks(ctx, fromHeight, toHeight)
}

// ScanRange 按目标地址集合与资产类别扫描指定区间并返回标准化 TRC-20 / TRX 转账记录。
// ScanRange scans [fromHeight, toHeight] and decodes matching TRC-20 and TRX transfers.
func (a *tronRPCHistoryAdapter) ScanRange(ctx context.Context, fromHeight, toHeight uint64, addresses, categories []string) ([]model.DecodedRecord, error) {
	wantTRC20, wantTRX := parseTRONBackfillCategories(categories)
	var topics []string
	if wantTRC20 {
		topics = append(topics, trondeco.TopicTRC20Transfer)
	}
	if wantTRX {
		topics = append(topics, trondeco.TopicNativeTRX)
	}
	if len(topics) == 0 {
		return nil, nil
	}
	rawEvents, err := a.scanner.FetchEvents(ctx, model.QueryPlan{
		FromHeight:    fromHeight,
		ToHeight:      toHeight,
		FullScan:      true,
		TopicsOrTypes: topics,
	})
	if err != nil {
		return nil, err
	}
	addrScope := scope.NewAddressScope(addresses)
	var records []model.DecodedRecord
	for i := range rawEvents {
		ev := &rawEvents[i]
		ok, err := addrScope.Match(ctx, ev)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		if wantTRX && ev.TopicOrType == trondeco.TopicNativeTRX {
			recs, err := a.trx.Decode(ctx, ev)
			if err != nil {
				return nil, err
			}
			records = append(records, recs...)
			continue
		}
		if wantTRC20 && ev.TopicOrType == trondeco.TopicTRC20Transfer {
			recs, err := a.trc20.Decode(ctx, ev)
			if err != nil {
				return nil, err
			}
			records = append(records, recs...)
		}
	}
	return records, nil
}

// parseTRONBackfillCategories 解析波场回填任务选择的资产类别（空集合默认 TRC-20 与 TRX）。
// parseTRONBackfillCategories parses category filters for TRON rpc_range backfills.
func parseTRONBackfillCategories(cats []string) (wantTRC20, wantTRX bool) {
	if len(cats) == 0 {
		return true, true
	}
	for _, raw := range cats {
		switch strings.ToLower(strings.TrimSpace(raw)) {
		case "trc20", "erc20":
			wantTRC20 = true
		case "trx", "native", "external":
			wantTRX = true
		}
	}
	return wantTRC20, wantTRX
}

// resolveTRONAPIKey 从环境变量读取对应波场网络的 TronGrid API Key（可选，留空走公开限额）。
// resolveTRONAPIKey resolves the optional TronGrid API key env var for a TRON network.
func resolveTRONAPIKey(network string) string {
	upper := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(network), "-", "_"))
	if strings.Contains(upper, "NILE") {
		if val := strings.TrimSpace(os.Getenv("TRON_NILE_API_KEY")); val != "" {
			return val
		}
	} else if strings.Contains(upper, "MAINNET") {
		if val := strings.TrimSpace(os.Getenv("TRON_MAINNET_API_KEY")); val != "" {
			return val
		}
	}
	return strings.TrimSpace(os.Getenv("TRONGRID_API_KEY"))
}

// buildTRONHistoryProviders 构建并挂载 trongrid 历史回填插件（复用节点客户端补齐 TRC-20 缺失的区块高度）。
// buildTRONHistoryProviders registers the TronGrid HistoryProvider plugin backed by node block-height lookups.
func buildTRONHistoryProviders(baseURL, apiKey string, timeout time.Duration, node *tronclient.Client) *backfill.HistoryProviderRegistry {
	reg := backfill.NewHistoryProviderRegistry()
	cli := trongrid.NewClient(baseURL, trongrid.Options{
		APIKey:      apiKey,
		Timeout:     timeout,
		MinInterval: 600 * time.Millisecond,
		MaxRetries:  3,
		BlockHeightResolver: func(ctx context.Context, txID string) (uint64, error) {
			info, err := node.GetTransactionInfoByID(ctx, txID)
			if err != nil {
				return 0, err
			}
			return info.BlockNumber, nil
		},
	})
	_ = reg.Register(cli)
	return reg
}

// solanaRPCHistoryAdapter 将 Solana RPC 客户端与 SolanaScanner 适配为 backfill.RPCHistoryScanner。
// solanaRPCHistoryAdapter adapts a Solana client and SolanaScanner to backfill.RPCHistoryScanner.
type solanaRPCHistoryAdapter struct {
	// 底层 Solana RPC 客户端。
	// Underlying Solana RPC client.
	client *solclient.Client
	// Solana 区块与指令扫描器。
	// Solana block/event scanner.
	scanner *solscanner.SolanaScanner
	// SPL Token 解码器。
	// SPL Token decoder.
	spl *soldeco.SPLTransferDecoder
	// 原生 SOL 解码器。
	// Native SOL decoder.
	sol *soldeco.SOLTransferDecoder
}

// newSolanaRPCHistoryAdapter 创建 Solana 标准节点历史补扫适配器。
// newSolanaRPCHistoryAdapter constructs a Solana RPC backfill adapter.
func newSolanaRPCHistoryAdapter(client *solclient.Client, scanner *solscanner.SolanaScanner) *solanaRPCHistoryAdapter {
	return &solanaRPCHistoryAdapter{
		client:  client,
		scanner: scanner,
		spl:     soldeco.NewSPLTransferDecoder(),
		sol:     soldeco.NewSOLTransferDecoder(),
	}
}

// LatestHeight 返回当前 Solana 最新 Slot 高度。
// LatestHeight returns the latest Solana slot.
func (a *solanaRPCHistoryAdapter) LatestHeight(ctx context.Context) (uint64, error) {
	return a.client.LatestHeight(ctx)
}

// ResolveTimeRange 复用二分查找将起止时间（Unix 秒）换算为 Solana Slot 区间。
// ResolveTimeRange binary-searches Solana slots for the requested Unix timestamp window.
func (a *solanaRPCHistoryAdapter) ResolveTimeRange(ctx context.Context, head uint64, fromUnix, toUnix int64) (uint64, uint64, error) {
	return blocktime.ResolveRange(ctx, &solanaHeaderClient{scanner: a.scanner}, head, fromUnix, toUnix)
}

// solanaHeaderClient 将 SolanaScanner 包装为 blocktime.HeaderFetcher。
// solanaHeaderClient adapts SolanaScanner.FetchBlocks to blocktime.HeaderFetcher.
type solanaHeaderClient struct {
	scanner *solscanner.SolanaScanner
}

// BatchHeaders 拉取指定 Slot 区间的区块摘要。
// BatchHeaders fetches Solana block summaries across [fromHeight, toHeight].
func (h *solanaHeaderClient) BatchHeaders(ctx context.Context, fromHeight, toHeight uint64) ([]model.RawBlock, error) {
	return h.scanner.FetchBlocks(ctx, fromHeight, toHeight)
}

// FetchBlocks 批量获取 Solana 规范区块摘要（自动忽略跳块）。
// FetchBlocks fetches canonical Solana blocks skipping empty slots.
func (a *solanaRPCHistoryAdapter) FetchBlocks(ctx context.Context, fromHeight, toHeight uint64) ([]model.RawBlock, error) {
	return a.scanner.FetchBlocks(ctx, fromHeight, toHeight)
}

// ScanRange 按目标地址与资产类别扫描 Slot 区间并返回 SPL / 原生 SOL 转账记录。
// ScanRange scans [fromHeight, toHeight] and decodes matching SPL and native SOL transfers.
func (a *solanaRPCHistoryAdapter) ScanRange(ctx context.Context, fromHeight, toHeight uint64, addresses, categories []string) ([]model.DecodedRecord, error) {
	wantSPL, wantSOL := parseSolanaBackfillCategories(categories)
	var topics []string
	if wantSPL {
		topics = append(topics, soldeco.TopicSPLTransfer)
	}
	if wantSOL {
		topics = append(topics, soldeco.TopicNativeSOL)
	}
	if len(topics) == 0 {
		return nil, nil
	}
	rawEvents, err := a.scanner.FetchEvents(ctx, model.QueryPlan{
		FromHeight:    fromHeight,
		ToHeight:      toHeight,
		FullScan:      true,
		TopicsOrTypes: topics,
	})
	if err != nil {
		return nil, err
	}
	addrScope := scope.NewAddressScope(addresses)
	var records []model.DecodedRecord
	for i := range rawEvents {
		ev := &rawEvents[i]
		ok, err := addrScope.Match(ctx, ev)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		if wantSOL && ev.TopicOrType == soldeco.TopicNativeSOL {
			recs, err := a.sol.Decode(ctx, ev)
			if err != nil {
				return nil, err
			}
			records = append(records, recs...)
			continue
		}
		if wantSPL && ev.TopicOrType == soldeco.TopicSPLTransfer {
			recs, err := a.spl.Decode(ctx, ev)
			if err != nil {
				return nil, err
			}
			records = append(records, recs...)
		}
	}
	return records, nil
}

// parseSolanaBackfillCategories 解析 Solana 回填任务勾选的资产类别。
// parseSolanaBackfillCategories parses category flags for Solana rpc_range backfills.
func parseSolanaBackfillCategories(cats []string) (wantSPL, wantSOL bool) {
	if len(cats) == 0 {
		return true, true
	}
	for _, raw := range cats {
		switch strings.ToLower(strings.TrimSpace(raw)) {
		case "spl", "token", "erc20":
			wantSPL = true
		case "sol", "native", "external":
			wantSOL = true
		}
	}
	return wantSPL, wantSOL
}

// resolveHeliusAPIKey 严格按网络读取 Helius API Key（禁止跨网回退）。
// resolveHeliusAPIKey reads the network-specific Helius API key without cross-network fallback.
func resolveHeliusAPIKey(network string) string {
	upper := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(network), "-", "_"))
	if strings.Contains(upper, "DEVNET") {
		return strings.TrimSpace(os.Getenv("HELIUS_DEVNET_API_KEY"))
	}
	if strings.Contains(upper, "MAINNET") {
		return strings.TrimSpace(os.Getenv("HELIUS_MAINNET_API_KEY"))
	}
	return strings.TrimSpace(os.Getenv("HELIUS_API_KEY"))
}

// buildSolanaHistoryProviders 为 Solana 网络构建并可选挂载 Helius 历史回填插件。
// buildSolanaHistoryProviders builds a HistoryProviderRegistry mounting Helius when an API key is set.
func buildSolanaHistoryProviders(network string, timeout time.Duration) *backfill.HistoryProviderRegistry {
	reg := backfill.NewHistoryProviderRegistry()
	if key := resolveHeliusAPIKey(network); key != "" {
		baseURL := "https://api.helius.xyz"
		if strings.Contains(strings.ToUpper(network), "DEVNET") {
			baseURL = "https://api-devnet.helius.xyz"
		}
		if cli, err := helius.NewProvider(helius.Options{
			BaseURL: baseURL,
			APIKey:  key,
			Timeout: timeout,
		}); err == nil {
			_ = reg.Register(cli)
		}
	}
	return reg
}
