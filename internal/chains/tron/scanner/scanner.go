package scanner

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"sync"

	tronaddr "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/tron/address"
	tronclient "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/tron/client"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/chains/tron/decoder"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/ports"
)

// 编译期断言，确保 TRONScanner 实现 BlockScanner 与 EventScanner 接口。
// Compile-time checks ensuring TRONScanner satisfies BlockScanner and EventScanner.
var (
	_ ports.BlockScanner = (*TRONScanner)(nil)
	_ ports.EventScanner = (*TRONScanner)(nil)
)

// MaxPushDownContracts 定义按合约下推 TronGrid 事件接口的合约数量上限（超出时切回整块回执扫描更省请求）。
// MaxPushDownContracts caps how many contracts use per-contract TronGrid event push-down before falling back to full-block scans.
const MaxPushDownContracts = 5

// BlockFetcher 抽象 TRONScanner 所需的最小波场节点读取能力（便于单测注入 Mock）。
// BlockFetcher abstracts the minimal TRON node queries required by TRONScanner.
type BlockFetcher interface {
	GetBlockByNum(ctx context.Context, num uint64) (tronclient.Block, error)
	GetTransactionInfoByBlockNum(ctx context.Context, num uint64) ([]tronclient.TransactionInfo, error)
}

// ContractEventFetcher 是支持按合约地址下推 Transfer 事件的可选接口（TronGrid /v1/contracts/*/events）。
// ContractEventFetcher is an optional interface implemented by TronGrid-compatible clients for contract-scoped push-down.
type ContractEventFetcher interface {
	GetContractTransferEvents(ctx context.Context, contractB58 string, blockNumber uint64) ([]tronclient.ContractEvent, error)
}

// Options 配置 TRONScanner 所属的链网络 ID。
// Options configures TRONScanner.
type Options struct {
	// 数据库 chain_network.id 外键。
	// Owning chain_network.id foreign key.
	ChainNetworkID uint64
}

// TRONScanner 负责拉取波场区块摘要以及合并计划下的 TRC-20 日志与原生 TRX 转账事件。
// TRONScanner fetches TRON block summaries and raw TRC-20 / native TRX transfer events.
type TRONScanner struct {
	// 底层波场区块与回执读取客户端。
	// Underlying TRON block/receipt fetcher.
	client BlockFetcher
	// 扫描器参数配置。
	// Scanner options.
	opts Options
	// 互斥锁保护最近区块缓存（避免 FetchBlocks 与 FetchEvents 对同一块重复发 getblockbynum）。
	// Mutex guarding the small recent-block cache shared between FetchBlocks and FetchEvents.
	mu sync.Mutex
	// 最近拉取的完整区块缓存（按高度索引，最多保留 16 块防止内存增长）。
	// Bounded recent full-block cache keyed by height (max 16 blocks).
	recentBlocks map[uint64]tronclient.Block
}

// NewTRONScanner 创建 TRON 区块与事件扫描器实例。
// NewTRONScanner constructs a TRONScanner.
func NewTRONScanner(client BlockFetcher, opts Options) *TRONScanner {
	return &TRONScanner{
		client:       client,
		opts:         opts,
		recentBlocks: make(map[uint64]tronclient.Block, 16),
	}
}

// getBlockCached 优先复用 FetchBlocks 刚拉取的区块，未命中时再调用节点 getblockbynum。
// getBlockCached returns a recently fetched block from cache or loads it from the node.
func (s *TRONScanner) getBlockCached(ctx context.Context, h uint64) (tronclient.Block, error) {
	s.mu.Lock()
	if blk, ok := s.recentBlocks[h]; ok {
		s.mu.Unlock()
		return blk, nil
	}
	s.mu.Unlock()

	blk, err := s.client.GetBlockByNum(ctx, h)
	if err != nil {
		return tronclient.Block{}, err
	}
	s.mu.Lock()
	if len(s.recentBlocks) >= 16 {
		clear(s.recentBlocks)
	}
	s.recentBlocks[h] = blk
	s.mu.Unlock()
	return blk, nil
}

// FetchBlocks 按高度闭区间拉取波场规范区块摘要（时间戳转为秒）。
// FetchBlocks fetches TRON block summaries over [fromHeight, toHeight].
func (s *TRONScanner) FetchBlocks(ctx context.Context, fromHeight, toHeight uint64) ([]model.RawBlock, error) {
	if fromHeight > toHeight {
		return nil, nil
	}
	out := make([]model.RawBlock, 0, toHeight-fromHeight+1)
	for h := fromHeight; h <= toHeight; h++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		blk, err := s.getBlockCached(ctx, h)
		if err != nil {
			return nil, err
		}
		out = append(out, tronclient.BlockToRawBlock(s.opts.ChainNetworkID, blk, model.FinalityConfirmed))
	}
	return out, nil
}

// FetchEvents 根据合并后的 QueryPlan 采集 TRC-20 Transfer 日志与原生 TRX 转账（严格过滤失败交易）。
// FetchEvents collects TRC-20 Transfer logs and native TRX transfers for successful transactions.
func (s *TRONScanner) FetchEvents(ctx context.Context, plan model.QueryPlan) ([]model.RawEvent, error) {
	if plan.FromHeight > plan.ToHeight {
		return nil, nil
	}
	wantTRC20, wantNative := resolveWantedTypes(plan.TopicsOrTypes)
	if !wantTRC20 && !wantNative {
		return nil, nil
	}
	contractSet := buildContractSet(plan.FullScan, plan.Contracts)

	var out []model.RawEvent
	for h := plan.FromHeight; h <= plan.ToHeight; h++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var blockHash string
		if wantNative {
			blk, err := s.getBlockCached(ctx, h)
			if err != nil {
				return nil, err
			}
			blockHash = strings.ToLower(strings.TrimSpace(blk.BlockID))
			out = append(out, extractNativeEvents(s.opts.ChainNetworkID, h, blockHash, blk.Transactions)...)
		}
		if wantTRC20 {
			// 当指定了少量合约（1..MaxPushDownContracts，任意 TRC-20 均适用）且节点支持时，优先走轻量按合约事件接口；
			// 若节点不支持 REST 事件 API（裸 java-tron），则自动平滑回退到整块回执扫描。
			// Prefer lightweight per-contract TronGrid event push-down when scoped to a few contracts, falling back automatically on unsupported nodes.
			if len(contractSet) > 0 && len(contractSet) <= MaxPushDownContracts {
				if cef, ok := s.client.(ContractEventFetcher); ok {
					evs, fbNeeded, err := s.fetchTRC20ByContracts(ctx, cef, h, blockHash, contractSet)
					if err != nil {
						return nil, err
					}
					if !fbNeeded {
						out = append(out, evs...)
						continue
					}
				}
			}
			infos, err := s.client.GetTransactionInfoByBlockNum(ctx, h)
			if err != nil {
				return nil, err
			}
			out = append(out, extractTRC20Events(s.opts.ChainNetworkID, h, blockHash, infos, contractSet)...)
		}
	}
	return out, nil
}

// fetchTRC20ByContracts 逐个合约调用 TronGrid /v1/contracts/{addr}/events?event_name=Transfer&block_number=...；
// 若遇到 ErrEventsAPINotSupported 则返回 fallback=true 交由调用方回退整块扫描。
// fetchTRC20ByContracts queries TronGrid events per contract, returning fallback=true if the node lacks the REST endpoint.
func (s *TRONScanner) fetchTRC20ByContracts(
	ctx context.Context,
	cef ContractEventFetcher,
	height uint64,
	blockHash string,
	contractSet map[string]struct{},
) ([]model.RawEvent, bool, error) {
	var out []model.RawEvent
	for contractB58 := range contractSet {
		events, err := cef.GetContractTransferEvents(ctx, contractB58, height)
		if err != nil {
			if errors.Is(err, tronclient.ErrEventsAPINotSupported) {
				return nil, true, nil
			}
			return nil, false, err
		}
		for _, ev := range events {
			if ev.EventName != "" && !strings.EqualFold(ev.EventName, "Transfer") {
				continue
			}
			fromRaw := eventFieldString(ev.Result, "from", "0")
			toRaw := eventFieldString(ev.Result, "to", "1")
			valRaw := eventFieldString(ev.Result, "value", "2")
			if fromRaw == "" || toRaw == "" || valRaw == "" {
				continue
			}
			amt, ok := new(big.Int).SetString(valRaw, 10)
			if !ok {
				continue
			}
			fromB58 := tronaddr.Normalize(fromRaw)
			toB58 := tronaddr.Normalize(toRaw)
			txHash := strings.ToLower(strings.TrimSpace(ev.TransactionID))
			tokenB58 := tronaddr.Normalize(ev.ContractAddress)
			if tokenB58 == "" {
				tokenB58 = contractB58
			}
			out = append(out, model.RawEvent{
				ChainNetworkID: s.opts.ChainNetworkID,
				ChainType:      model.ChainTypeTRON,
				BlockHeight:    height,
				BlockHash:      blockHash,
				TxHash:         txHash,
				TxIndex:        uint(ev.EventIndex),
				EventIndex:     strconv.Itoa(ev.EventIndex),
				ContractAddr:   tokenB58,
				Participants:   []string{fromB58, toB58},
				TopicOrType:    decoder.TopicTRC20Transfer,
				Payload: &decoder.TRC20ParsedPayload{
					ContractAddress: tokenB58,
					From:            fromB58,
					To:              toB58,
					Amount:          amt,
				},
			})
		}
	}
	return out, false, nil
}

// eventFieldString 从 TronGrid 事件 result map 中按主字段名或位置下标提取字符串值。
// eventFieldString extracts a string field from a TronGrid event result map using primary or positional keys.
func eventFieldString(m map[string]any, primary, positional string) string {
	for _, k := range []string{primary, positional} {
		v, ok := m[k]
		if !ok || v == nil {
			continue
		}
		if s := strings.TrimSpace(fmt.Sprint(v)); s != "" {
			return s
		}
	}
	return ""
}

// extractNativeEvents 从区块交易列表提取成功的非零 TransferContract（原生 TRX）事件。
// extractNativeEvents extracts successful non-zero native TRX TransferContract events.
func extractNativeEvents(netID, height uint64, blockHash string, txs []tronclient.Transaction) []model.RawEvent {
	var out []model.RawEvent
	for idx, tx := range txs {
		if !txSucceeded(tx) {
			continue
		}
		txHash := strings.ToLower(strings.TrimSpace(tx.TxID))
		for cIdx, c := range tx.RawData.Contract {
			if c.Type != "TransferContract" {
				continue
			}
			v := c.Parameter.Value
			if v.Amount <= 0 {
				continue
			}
			fromB58 := tronaddr.Normalize(v.OwnerAddress)
			toB58 := tronaddr.Normalize(v.ToAddress)
			eventIdx := "tx"
			if cIdx > 0 {
				eventIdx = "tx:" + strconv.Itoa(cIdx)
			}
			out = append(out, model.RawEvent{
				ChainNetworkID: netID,
				ChainType:      model.ChainTypeTRON,
				BlockHeight:    height,
				BlockHash:      blockHash,
				TxHash:         txHash,
				TxIndex:        uint(idx),
				EventIndex:     eventIdx,
				Participants:   []string{fromB58, toB58},
				TopicOrType:    decoder.TopicNativeTRX,
				Payload: &decoder.NativeTRXPayload{
					From:   fromB58,
					To:     toB58,
					Amount: big.NewInt(v.Amount),
				},
			})
		}
	}
	return out
}

// extractTRC20Events 从区块交易回执提取成功的 TRC-20 Transfer 事件日志（保留 Base58 大小写）。
// extractTRC20Events extracts successful TRC-20 Transfer logs from block transaction infos.
func extractTRC20Events(
	netID, height uint64,
	blockHash string,
	infos []tronclient.TransactionInfo,
	contractSet map[string]struct{},
) []model.RawEvent {
	var out []model.RawEvent
	for txIdx, info := range infos {
		if res := strings.ToUpper(strings.TrimSpace(info.Receipt.Result)); res != "" && res != "SUCCESS" {
			continue
		}
		txHash := strings.ToLower(strings.TrimSpace(info.ID))
		for logIdx, lg := range info.Log {
			if len(lg.Topics) != 3 {
				continue
			}
			if strings.ToLower(strings.TrimPrefix(lg.Topics[0], "0x")) != decoder.TopicTRC20Transfer {
				continue
			}
			contractB58 := tronaddr.Normalize(lg.Address)
			if len(contractSet) > 0 {
				if _, ok := contractSet[contractB58]; !ok {
					continue
				}
			}
			fromB58, err := tronaddr.TopicToBase58(lg.Topics[1])
			if err != nil {
				continue
			}
			toB58, err := tronaddr.TopicToBase58(lg.Topics[2])
			if err != nil {
				continue
			}
			out = append(out, model.RawEvent{
				ChainNetworkID: netID,
				ChainType:      model.ChainTypeTRON,
				BlockHeight:    height,
				BlockHash:      blockHash,
				TxHash:         txHash,
				TxIndex:        uint(txIdx),
				EventIndex:     strconv.Itoa(logIdx),
				ContractAddr:   contractB58,
				Participants:   []string{fromB58, toB58},
				TopicOrType:    decoder.TopicTRC20Transfer,
				Payload: &decoder.TRC20LogPayload{
					ContractAddress: contractB58,
					Topics:          lg.Topics,
					Data:            lg.Data,
				},
			})
		}
	}
	return out
}

// txSucceeded 判断波场交易执行结果是否成功（ret 为空或首条为 SUCCESS）。
// txSucceeded returns true if a TRON transaction's contractRet indicates SUCCESS.
func txSucceeded(tx tronclient.Transaction) bool {
	if len(tx.Ret) == 0 {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(tx.Ret[0].ContractRet), "SUCCESS")
}

// resolveWantedTypes 解析 QueryPlan 需要采集的事件类别（空集合默认采集 TRC-20 与原生 TRX）。
// resolveWantedTypes determines whether TRC-20 logs and/or native TRX transfers are requested.
func resolveWantedTypes(types []string) (wantTRC20, wantNative bool) {
	if len(types) == 0 {
		return true, true
	}
	for _, t := range types {
		switch strings.ToLower(strings.TrimSpace(t)) {
		case decoder.TopicTRC20Transfer:
			wantTRC20 = true
		case decoder.TopicNativeTRX:
			wantNative = true
		}
	}
	return wantTRC20, wantNative
}

// buildContractSet 将合约白名单转换为 Base58 哈希集合（全量扫描时返回 nil）。
// buildContractSet builds a normalized Base58 contract allowlist map when not full scanning.
func buildContractSet(fullScan bool, contracts []string) map[string]struct{} {
	if fullScan || len(contracts) == 0 {
		return nil
	}
	out := make(map[string]struct{}, len(contracts))
	for _, c := range contracts {
		if norm := tronaddr.Normalize(c); norm != "" {
			out[norm] = struct{}{}
		}
	}
	return out
}
