package scanner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"sync"

	solclient "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/solana/client"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/chains/solana/decoder"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/ports"
)

// 编译期断言，确保 SolanaScanner 实现 BlockScanner 与 EventScanner 接口。
// Compile-time assertions ensuring SolanaScanner satisfies BlockScanner and EventScanner.
var (
	_ ports.BlockScanner = (*SolanaScanner)(nil)
	_ ports.EventScanner = (*SolanaScanner)(nil)
)

const (
	// SystemProgramID 是 Solana 原生系统程序地址。
	// SystemProgramID is the canonical Solana System Program ID.
	SystemProgramID = "11111111111111111111111111111111"
	// TokenProgramID 是经典 SPL Token 程序地址。
	// TokenProgramID is the canonical SPL Token Program ID.
	TokenProgramID = "TokenkegQfeZyiNwAJbNbGKPFXCWuBvf9Ss623VQ5DA"
	// Token2022ProgramID 是新一代 SPL Token-2022 程序地址。
	// Token2022ProgramID is the canonical SPL Token-2022 Program ID.
	Token2022ProgramID = "TokenzQdBNbLqP5VEhdkAS6EPFLC1PHnBqCXEpPxuEb"
)

// BlockFetcher 抽象 SolanaScanner 所需的最小节点读取能力（便于单测注入 Mock）。
// BlockFetcher abstracts the minimal Solana RPC queries required by SolanaScanner.
type BlockFetcher interface {
	GetBlocks(ctx context.Context, startSlot, endSlot uint64) ([]uint64, error)
	GetBlock(ctx context.Context, slot uint64) (solclient.Block, error)
}

// Options 配置 SolanaScanner 参数。
// Options configures SolanaScanner.
type Options struct {
	// 数据库 chain_network.id 外键。
	// Owning chain_network.id foreign key.
	ChainNetworkID uint64
	// 区块最终性标签（默认为 finalized 或 confirmed）。
	// Finality label stamped on fetched RawBlock records.
	Finality model.FinalityStatus
}

// SolanaScanner 负责拉取 Solana 规范 Slot 区块及提取顶层/CPI 内部 SPL 与原生 SOL 转账事件。
// SolanaScanner fetches Solana slot blocks and extracts outer/inner SPL and native SOL transfer events.
type SolanaScanner struct {
	// 底层 Solana RPC 读取客户端。
	// Underlying Solana block fetcher.
	client BlockFetcher
	// 扫描器参数。
	// Scanner options.
	opts Options
	// 互斥锁保护最近区块缓存（避免 FetchBlocks 与 FetchEvents 重复调 getBlock）。
	// Mutex guarding the small recent-block cache shared across FetchBlocks and FetchEvents.
	mu sync.Mutex
	// 最近拉取的区块缓存（按 Slot 索引，最多保留 16 个防内存膨胀）。
	// Bounded recent full-block cache keyed by slot (max 16 entries).
	recentBlocks map[uint64]solclient.Block
}

// NewSolanaScanner 创建 Solana 区块与事件扫描器实例。
// NewSolanaScanner constructs a SolanaScanner.
func NewSolanaScanner(client BlockFetcher, opts Options) *SolanaScanner {
	if opts.Finality == "" {
		opts.Finality = model.FinalityConfirmed
	}
	return &SolanaScanner{
		client:       client,
		opts:         opts,
		recentBlocks: make(map[uint64]solclient.Block, 16),
	}
}

// getBlockCached 优先复用 FetchBlocks 已拉取的完整区块，跳块返回 ErrSlotSkipped。
// getBlockCached reuses cached blocks when available and propagates ErrSlotSkipped.
func (s *SolanaScanner) getBlockCached(ctx context.Context, slot uint64) (solclient.Block, error) {
	s.mu.Lock()
	if blk, ok := s.recentBlocks[slot]; ok {
		s.mu.Unlock()
		return blk, nil
	}
	s.mu.Unlock()

	blk, err := s.client.GetBlock(ctx, slot)
	if err != nil {
		return solclient.Block{}, err
	}
	s.mu.Lock()
	if len(s.recentBlocks) >= 16 {
		clear(s.recentBlocks)
	}
	s.recentBlocks[slot] = blk
	s.mu.Unlock()
	return blk, nil
}

// FetchBlocks 按闭区间拉取实际出块的 Solana 区块摘要（自动忽略跳块）。
// FetchBlocks fetches produced Solana blocks over [fromSlot, toSlot], skipping empty slots gracefully.
func (s *SolanaScanner) FetchBlocks(ctx context.Context, fromSlot, toSlot uint64) ([]model.RawBlock, error) {
	if fromSlot > toSlot {
		return nil, nil
	}
	slots, err := s.client.GetBlocks(ctx, fromSlot, toSlot)
	if err != nil {
		return nil, err
	}
	out := make([]model.RawBlock, 0, len(slots))
	for _, slot := range slots {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		blk, err := s.getBlockCached(ctx, slot)
		if err != nil {
			if errors.Is(err, solclient.ErrSlotSkipped) {
				continue
			}
			return nil, err
		}
		out = append(out, solclient.BlockToRawBlock(s.opts.ChainNetworkID, blk, s.opts.Finality))
	}
	return out, nil
}

// FetchEvents 从目标 Slot 区间提取成功交易的顶层与内部 CPI SPL / 原生 SOL 转账事件。
// FetchEvents extracts outer and inner SPL and native SOL transfer events from successful transactions.
func (s *SolanaScanner) FetchEvents(ctx context.Context, plan model.QueryPlan) ([]model.RawEvent, error) {
	if plan.FromHeight > plan.ToHeight {
		return nil, nil
	}
	wantSPL, wantNative := resolveWantedTypes(plan.TopicsOrTypes)
	if !wantSPL && !wantNative {
		return nil, nil
	}
	mintSet := buildMintSet(plan.FullScan, plan.Contracts)

	slots, err := s.client.GetBlocks(ctx, plan.FromHeight, plan.ToHeight)
	if err != nil {
		return nil, err
	}

	var out []model.RawEvent
	for _, slot := range slots {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		blk, err := s.getBlockCached(ctx, slot)
		if err != nil {
			if errors.Is(err, solclient.ErrSlotSkipped) {
				continue
			}
			return nil, err
		}
		blkHash := strings.TrimSpace(blk.Blockhash)
		for txIdx, tx := range blk.Transactions {
			// 严格过滤链上执行失败的交易。
			// Strictly skip failed transactions where meta.err is non-nil.
			if tx.Meta != nil && tx.Meta.Err != nil {
				continue
			}
			if len(tx.Transaction.Signatures) == 0 {
				continue
			}
			sig := strings.TrimSpace(tx.Transaction.Signatures[0])
			if sig == "" {
				continue
			}
			var mints map[string]string
			if wantSPL && tx.Meta != nil {
				mints = accountMints(tx.Transaction.Message.AccountKeys, tx.Meta)
			}
			collect := func(evIdx string, inst solclient.Instruction) error {
				ev, ok, err := parseInstruction(s.opts.ChainNetworkID, slot, blkHash, sig, uint(txIdx), evIdx, inst, wantSPL, wantNative, mintSet, mints)
				if err != nil {
					return fmt.Errorf("slot %d tx %s instruction %s: %w", slot, sig, evIdx, err)
				}
				if ok {
					out = append(out, ev)
				}
				return nil
			}

			// 1) 提取顶层指令（event_index 形如 "0"、"1"）。
			// 1) Extract top-level instructions (event_index formatted as "0", "1", ...).
			for iIdx, inst := range tx.Transaction.Message.Instructions {
				evIdx := strconv.Itoa(iIdx)
				if err := collect(evIdx, inst); err != nil {
					return nil, err
				}
			}
			// 2) 提取 CPI 内部指令（event_index 形如 "0:0"、"0:1"）。
			// 2) Extract CPI inner instructions (event_index formatted as "outer:inner").
			if tx.Meta != nil {
				for _, grp := range tx.Meta.InnerInstructions {
					for subIdx, inst := range grp.Instructions {
						evIdx := fmt.Sprintf("%d:%d", grp.Index, subIdx)
						if err := collect(evIdx, inst); err != nil {
							return nil, err
						}
					}
				}
			}
		}
	}
	return out, nil
}

// accountMints 合并交易前后余额，存在冲突的账户用空字符串标记。
// accountMints merges pre/post balances, marking conflicting accounts with an empty mint.
func accountMints(keys []solclient.AccountKey, meta *solclient.TransactionMeta) map[string]string {
	mints := make(map[string]string)
	for _, balances := range [][]solclient.TokenBalance{meta.PreTokenBalances, meta.PostTokenBalances} {
		for _, b := range balances {
			if b.AccountIndex == nil || *b.AccountIndex < 0 || *b.AccountIndex >= len(keys) {
				continue
			}
			key, mint := keys[*b.AccountIndex].Pubkey, strings.TrimSpace(b.Mint)
			if key == "" || mint == "" {
				continue
			}
			if prev, exists := mints[key]; exists && prev != mint {
				mint = ""
			}
			mints[key] = mint
		}
	}
	return mints
}

// parseInstruction 解析单条 jsonParsed Solana 指令为 SPL 或原生 SOL RawEvent。
// parseInstruction converts a parsed Solana instruction into a RawEvent when matching requested types.
func parseInstruction(
	netID, slot uint64,
	blkHash, sig string,
	txIdx uint,
	eventIdx string,
	inst solclient.Instruction,
	wantSPL, wantNative bool,
	mintSet map[string]struct{},
	mints map[string]string,
) (model.RawEvent, bool, error) {
	if len(inst.Parsed) == 0 || string(inst.Parsed) == "null" {
		return model.RawEvent{}, false, nil
	}
	var body solclient.ParsedBody
	dec := json.NewDecoder(bytes.NewReader(inst.Parsed))
	dec.UseNumber()
	if err := dec.Decode(&body); err != nil {
		return model.RawEvent{}, false, nil
	}
	prog := strings.ToLower(strings.TrimSpace(inst.Program))
	progID := strings.TrimSpace(inst.ProgramID)

	// 原生 SOL transfer 指令。
	// Native SOL System Program transfer instruction.
	if wantNative && (prog == "system" || progID == SystemProgramID) && body.Type == "transfer" {
		from := infoStr(body.Info, "source")
		to := infoStr(body.Info, "destination")
		lamports, ok := infoBigInt(body.Info, "lamports")
		if !ok || lamports.Sign() <= 0 || from == "" || to == "" {
			return model.RawEvent{}, false, nil
		}
		return model.RawEvent{
			ChainNetworkID: netID,
			ChainType:      model.ChainTypeSolana,
			BlockHeight:    slot,
			BlockHash:      blkHash,
			TxHash:         sig,
			TxIndex:        txIdx,
			EventIndex:     eventIdx,
			Participants:   []string{from, to},
			TopicOrType:    decoder.TopicNativeSOL,
			Payload: &decoder.NativeSOLPayload{
				From:     from,
				To:       to,
				Lamports: lamports,
			},
		}, true, nil
	}

	// SPL Token / Token-2022 transfer 与 transferChecked 指令。
	// SPL Token / Token-2022 transfer and transferChecked instructions.
	if wantSPL && (prog == "spl-token" || prog == "spl-token-2022" || progID == TokenProgramID || progID == Token2022ProgramID) {
		if body.Type != "transfer" && body.Type != "transferChecked" {
			return model.RawEvent{}, false, nil
		}
		from := infoStr(body.Info, "source")
		to := infoStr(body.Info, "destination")
		var (
			amt *big.Int
			ok  bool
		)
		if body.Type == "transferChecked" {
			if ta, isMap := body.Info["tokenAmount"].(map[string]any); isMap {
				amt, ok = infoBigInt(ta, "amount")
			}
		}
		if !ok {
			amt, ok = infoBigInt(body.Info, "amount")
		}
		if !ok || amt.Sign() <= 0 || from == "" || to == "" {
			return model.RawEvent{}, false, nil
		}
		mint := infoStr(body.Info, "mint")
		if mint == "" {
			for _, account := range []string{from, to} {
				if candidate, found := mints[account]; found {
					if candidate == "" || (mint != "" && mint != candidate) {
						return model.RawEvent{}, false, fmt.Errorf("conflicting SPL transfer mint for accounts %s and %s", from, to)
					}
					mint = candidate
				}
			}
			if mint == "" {
				return model.RawEvent{}, false, fmt.Errorf("missing SPL transfer mint for accounts %s and %s", from, to)
			}
		}
		if len(mintSet) > 0 {
			if _, ok := mintSet[mint]; !ok {
				return model.RawEvent{}, false, nil
			}
		}
		return model.RawEvent{
			ChainNetworkID: netID,
			ChainType:      model.ChainTypeSolana,
			BlockHeight:    slot,
			BlockHash:      blkHash,
			TxHash:         sig,
			TxIndex:        txIdx,
			EventIndex:     eventIdx,
			ContractAddr:   mint,
			Participants:   []string{from, to},
			TopicOrType:    decoder.TopicSPLTransfer,
			Payload: &decoder.SPLTransferPayload{
				Mint:   mint,
				From:   from,
				To:     to,
				Amount: amt,
			},
		}, true, nil
	}
	return model.RawEvent{}, false, nil
}

// resolveWantedTypes 解析 QueryPlan 需要采集的 Solana 事件类别（空集合默认采集 SPL 与原生 SOL）。
// resolveWantedTypes determines whether SPL and/or native SOL events are requested.
func resolveWantedTypes(types []string) (wantSPL, wantNative bool) {
	if len(types) == 0 {
		return true, true
	}
	for _, t := range types {
		switch strings.ToLower(strings.TrimSpace(t)) {
		case decoder.TopicSPLTransfer:
			wantSPL = true
		case decoder.TopicNativeSOL:
			wantNative = true
		}
	}
	return wantSPL, wantNative
}

// buildMintSet 构造大小写敏感的 Base58 SPL Mint 白名单集合。
// buildMintSet constructs a case-sensitive Base58 mint allowlist when not full scanning.
func buildMintSet(fullScan bool, mints []string) map[string]struct{} {
	if fullScan || len(mints) == 0 {
		return nil
	}
	out := make(map[string]struct{}, len(mints))
	for _, m := range mints {
		if clean := strings.TrimSpace(m); clean != "" {
			out[clean] = struct{}{}
		}
	}
	return out
}

// infoStr 从指令 info map 中读取去除首尾空格的字符串值。
// infoStr reads a trimmed string field from an instruction info map.
func infoStr(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return strings.TrimSpace(s)
}

// infoBigInt 安全将 JSON 数字或十进制字符串解析为 *big.Int。
// infoBigInt parses a JSON number or decimal string field into *big.Int.
func infoBigInt(m map[string]any, key string) (*big.Int, bool) {
	v, ok := m[key]
	if !ok || v == nil {
		return nil, false
	}
	switch x := v.(type) {
	case string:
		n, good := new(big.Int).SetString(strings.TrimSpace(x), 10)
		return n, good
	case json.Number:
		n, good := new(big.Int).SetString(strings.TrimSpace(x.String()), 10)
		return n, good
	default:
		return nil, false
	}
}
