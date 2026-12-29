package alchemy

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"strconv"
	"strings"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/chains/evm/mapper"
)

// transferReceipt 仅解析校验交易及定位 Transfer 日志所需的回执字段。
// transferReceipt keeps just the fields needed to verify the transaction and locate its Transfer logs.
type transferReceipt struct {
	Hash   string          `json:"transactionHash"`
	Height *hexutil.Uint64 `json:"blockNumber"`
	Logs   []struct {
		Address string          `json:"address"`
		Topics  []common.Hash   `json:"topics"`
		Data    hexutil.Bytes   `json:"data"`
		Index   *hexutil.Uint64 `json:"logIndex"`
		Removed bool            `json:"removed"`
	} `json:"logs"`
}

// parseIndex 解析十进制或显式 0x 十六进制序号（零是有效位置）。
// parseIndex accepts decimal or explicitly hexadecimal positions, including zero.
func parseIndex(s string) (uint64, bool) {
	base := 10
	if strings.HasPrefix(s, "0x") || strings.HasPrefix(s, "0X") {
		base, s = 16, s[2:]
	}
	n, err := strconv.ParseUint(s, base, 64)
	return n, err == nil
}

// logIndex 优先使用明确的日志位置；不透明 ID 必须按回执唯一定位，不按返回顺序分配位置。
// logIndex uses an explicit log locator or a unique receipt match, never provider row order.
func (c *Client) logIndex(ctx context.Context, item TransferItem, explicit json.RawMessage, uid, tokenID string, receipts map[string]*transferReceipt) (uint64, error) {
	field := string(explicit)
	if len(field) > 0 && field[0] == '"' {
		if err := json.Unmarshal(explicit, &field); err != nil {
			return 0, err
		}
	}
	n, hasField := parseIndex(field)
	hash, suffix, hasID := strings.Cut(strings.TrimSpace(uid), ":log:")
	idIndex, validID := parseIndex(suffix)
	hasID = hasID && validID && strings.EqualFold(hash, item.TxHash)
	if hasField && hasID && n != idIndex {
		return 0, fmt.Errorf("conflicting log indices in %s", item.TxHash)
	}
	if hasField {
		return n, nil
	}
	if hasID {
		return idIndex, nil
	}

	r := receipts[item.TxHash]
	if r == nil {
		body, err := json.Marshal(map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "eth_getTransactionReceipt", "params": []string{item.TxHash},
		})
		if err != nil {
			return 0, err
		}
		raw, err := c.postWithRetry(ctx, body)
		if err != nil {
			return 0, err
		}
		var resp struct {
			Result *transferReceipt    `json:"result"`
			Error  *struct{ Code int } `json:"error"`
		}
		if err := json.Unmarshal(raw, &resp); err != nil {
			return 0, fmt.Errorf("decode receipt for %s: %w", item.TxHash, err)
		}
		if resp.Error != nil || resp.Result == nil || !strings.EqualFold(resp.Result.Hash, item.TxHash) {
			return 0, fmt.Errorf("missing or mismatched receipt for %s", item.TxHash)
		}
		r = resp.Result
		receipts[item.TxHash] = r
	}
	if r.Height == nil || uint64(*r.Height) != item.BlockHeight {
		return 0, fmt.Errorf("receipt block mismatch for %s", item.TxHash)
	}
	return r.matchLog(item, tokenID)
}

// matchLog 比较标准 Transfer 的合约、地址及精确金额或 NFT 编号，拒绝缺失或有歧义的位置。
// matchLog compares contract, parties and exact amount or NFT ID, rejecting missing or ambiguous positions.
func (r *transferReceipt) matchLog(item TransferItem, tokenID string) (uint64, error) {
	if !common.IsHexAddress(item.From) || !common.IsHexAddress(item.To) {
		return 0, fmt.Errorf("invalid transfer addresses in %s", item.TxHash)
	}
	from, to := common.HexToHash(item.From), common.HexToHash(item.To)
	var nftID *big.Int
	if item.Category == "erc721" {
		base := 10
		if strings.HasPrefix(tokenID, "0x") {
			tokenID, base = tokenID[2:], 16
		}
		var ok bool
		if nftID, ok = new(big.Int).SetString(tokenID, base); !ok || nftID.Sign() < 0 || nftID.BitLen() > 256 {
			return 0, fmt.Errorf("missing or invalid ERC721 token ID in %s", item.TxHash)
		}
	}
	var match *hexutil.Uint64
	for _, l := range r.Logs {
		if l.Removed || !strings.EqualFold(l.Address, item.TokenAddress) || len(l.Topics) < 3 ||
			l.Topics[0] != mapper.TransferEventTopic || l.Topics[1] != from || l.Topics[2] != to {
			continue
		}
		if nftID != nil {
			if len(l.Topics) != 4 || l.Topics[3].Big().Cmp(nftID) != 0 {
				continue
			}
		} else if len(l.Topics) != 3 || len(l.Data) != 32 || new(big.Int).SetBytes(l.Data).Cmp(item.Amount) != 0 {
			continue
		}
		if match != nil || l.Index == nil {
			return 0, fmt.Errorf("no unique log position for %s transfer in %s", item.Category, item.TxHash)
		}
		match = l.Index
	}
	if match == nil {
		return 0, fmt.Errorf("no matching %s log in %s", item.Category, item.TxHash)
	}
	return uint64(*match), nil
}
