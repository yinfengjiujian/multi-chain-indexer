package client

import (
	"context"
	"fmt"
	"math/big"
	"strings"

	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/rpc"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/chains/evm/decoder"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
)

// rpcFullBlock 描述 eth_getBlockByNumber(num, true) 返回的含交易列表的区块结构。
// rpcFullBlock decodes a full block returned by eth_getBlockByNumber(num, true).
type rpcFullBlock struct {
	Number       string      `json:"number"`
	Hash         string      `json:"hash"`
	Transactions []rpcFullTx `json:"transactions"`
}

// rpcFullTx 描述原生 ETH 扫描所需的最小交易字段。
// rpcFullTx captures the minimal transaction fields needed for native ETH transfer scanning.
type rpcFullTx struct {
	Hash             string `json:"hash"`
	From             string `json:"from"`
	To               string `json:"to"`
	Value            string `json:"value"`
	TransactionIndex string `json:"transactionIndex"`
}

// rpcTxReceipt 仅反序列化交易执行状态字段（0x1 成功 / 0x0 失败）。
// rpcTxReceipt decodes only the execution status field (0x1 success / 0x0 reverted).
type rpcTxReceipt struct {
	Status string `json:"status"`
}

// BatchNativeTxEvents 批量拉取完整区块交易，仅筛选非零原生转账并批量校验 Receipt 执行状态。
// BatchNativeTxEvents fetches full blocks, filters non-zero sends, and batch-verifies receipt execution status.
func (c *EVMClient) BatchNativeTxEvents(ctx context.Context, fromHeight, toHeight uint64) ([]model.RawEvent, error) {
	if fromHeight > toHeight {
		return nil, fmt.Errorf("invalid native tx range: %d > %d", fromHeight, toHeight)
	}
	count := int(toHeight - fromHeight + 1)
	blocks := make([]*rpcFullBlock, count)
	elems := make([]rpc.BatchElem, count)
	for i := range count {
		elems[i] = rpc.BatchElem{
			Method: "eth_getBlockByNumber",
			Args:   []any{hexutil.EncodeUint64(fromHeight + uint64(i)), true},
			Result: &blocks[i],
		}
	}

	if err := c.withTimeoutAndRetry(ctx, func(callCtx context.Context) error {
		if err := c.rpcClient.BatchCallContext(callCtx, elems); err != nil {
			return err
		}
		for i, el := range elems {
			if el.Error != nil {
				return el.Error
			}
			if blocks[i] == nil || blocks[i].Hash == "" {
				return fmt.Errorf("%w: missing full block %d", errMissingBlock, fromHeight+uint64(i))
			}
		}
		return nil
	}); err != nil {
		return nil, err
	}

	// 先挑出非零且非合约部署（to 非空）的候选交易，再一次性批量查 Receipt 状态。
	// Collect non-zero non-creation candidate transactions, then batch-verify receipt statuses once.
	type candidate struct {
		event model.RawEvent
		pay   *decoder.NativeTransferPayload
	}
	var cands []candidate
	for i, b := range blocks {
		height := fromHeight + uint64(i)
		blockHash := strings.ToLower(b.Hash)
		for _, tx := range b.Transactions {
			if strings.TrimSpace(tx.To) == "" || tx.Value == "" || tx.Value == "0x0" {
				continue
			}
			val, err := hexutil.DecodeBig(tx.Value)
			if err != nil || val.Sign() <= 0 {
				continue
			}
			var txIdx uint
			if tx.TransactionIndex != "" {
				if idx, err := hexutil.DecodeUint64(tx.TransactionIndex); err == nil {
					txIdx = uint(idx)
				}
			}
			from := strings.ToLower(tx.From)
			to := strings.ToLower(tx.To)
			pay := &decoder.NativeTransferPayload{
				From:    from,
				To:      to,
				Value:   new(big.Int).Set(val),
				Success: false,
			}
			cands = append(cands, candidate{
				event: model.RawEvent{
					ChainNetworkID: c.opts.ChainNetworkID,
					ChainType:      model.ChainTypeEVM,
					BlockHeight:    height,
					BlockHash:      blockHash,
					TxHash:         strings.ToLower(tx.Hash),
					TxIndex:        txIdx,
					EventIndex:     "tx",
					Participants:   []string{from, to},
					TopicOrType:    decoder.TopicNativeTransfer,
					Payload:        pay,
				},
				pay: pay,
			})
		}
	}
	if len(cands) == 0 {
		return nil, nil
	}

	// 批量查询候选交易的 Receipt 状态，过滤掉 revert 失败的交易。
	// Batch-query receipt status for candidates so reverted transactions are excluded.
	receipts := make([]*rpcTxReceipt, len(cands))
	rcElems := make([]rpc.BatchElem, len(cands))
	for i, cand := range cands {
		rcElems[i] = rpc.BatchElem{
			Method: "eth_getTransactionReceipt",
			Args:   []any{cand.event.TxHash},
			Result: &receipts[i],
		}
	}
	if err := c.withTimeoutAndRetry(ctx, func(callCtx context.Context) error {
		if err := c.rpcClient.BatchCallContext(callCtx, rcElems); err != nil {
			return err
		}
		for _, el := range rcElems {
			if el.Error != nil {
				return el.Error
			}
		}
		return nil
	}); err != nil {
		return nil, fmt.Errorf("batch receipts [%d,%d]: %w", fromHeight, toHeight, err)
	}

	out := make([]model.RawEvent, 0, len(cands))
	for i, cand := range cands {
		if receipts[i] != nil && receipts[i].Status == "0x1" {
			cand.pay.Success = true
			out = append(out, cand.event)
		}
	}
	return out, nil
}
