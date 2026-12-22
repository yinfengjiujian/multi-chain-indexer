package decoder

import (
	"context"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/chains/evm/mapper"
)

// TestERC20TransferDecoder 验证标准 ERC-20 解码及跳过 ERC-721 / Removed / 非法长度日志。
// TestERC20TransferDecoder verifies standard ERC-20 decoding and skipping ERC-721, removed, and short-data logs.
func TestERC20TransferDecoder(t *testing.T) {
	ctx := context.Background()
	dec := NewERC20TransferDecoder()
	from := common.HexToAddress("0x1111111111111111111111111111111111111111")
	to := common.HexToAddress("0x2222222222222222222222222222222222222222")
	token := common.HexToAddress("0x3333333333333333333333333333333333333333")
	wantAmount := new(big.Int).Mul(big.NewInt(100), big.NewInt(1e18))
	data := common.LeftPadBytes(wantAmount.Bytes(), 32)

	t.Run("valid erc20 transfer", func(t *testing.T) {
		raw := mapper.LogToRawEvent(1, types.Log{
			Address:     token,
			Topics:      []common.Hash{mapper.TransferEventTopic, common.BytesToHash(from.Bytes()), common.BytesToHash(to.Bytes())},
			Data:        data,
			BlockNumber: 42,
			BlockHash:   common.HexToHash("0xabc"),
			TxHash:      common.HexToHash("0xdef"),
			TxIndex:     2,
			Index:       5,
		})
		records, err := dec.Decode(ctx, &raw)
		if err != nil {
			t.Fatalf("Decode error: %v", err)
		}
		if len(records) != 1 || records[0].Transfer == nil {
			t.Fatalf("expected 1 decoded transfer, got %+v", records)
		}
		tr := records[0].Transfer
		if tr.Amount.Cmp(wantAmount) != 0 || tr.FromAddress != "0x1111111111111111111111111111111111111111" || tr.ToAddress != "0x2222222222222222222222222222222222222222" {
			t.Fatalf("unexpected decoded transfer: %+v", tr)
		}
		if tr.DecoderName != NameERC20Transfer || tr.DecoderVersion != VersionV1 {
			t.Fatalf("unexpected decoder metadata: %s@%s", tr.DecoderName, tr.DecoderVersion)
		}
	})

	t.Run("skip erc721 4 topics", func(t *testing.T) {
		raw := mapper.LogToRawEvent(1, types.Log{
			Address: token,
			Topics: []common.Hash{
				mapper.TransferEventTopic,
				common.BytesToHash(from.Bytes()),
				common.BytesToHash(to.Bytes()),
				common.BigToHash(big.NewInt(777)),
			},
			Data: nil,
		})
		records, err := dec.Decode(ctx, &raw)
		if err != nil || len(records) != 0 {
			t.Fatalf("expected ERC-721 log skipped, got records=%+v err=%v", records, err)
		}
	})

	t.Run("skip removed log", func(t *testing.T) {
		raw := mapper.LogToRawEvent(1, types.Log{
			Address: token,
			Topics:  []common.Hash{mapper.TransferEventTopic, common.BytesToHash(from.Bytes()), common.BytesToHash(to.Bytes())},
			Data:    data,
			Removed: true,
		})
		records, err := dec.Decode(ctx, &raw)
		if err != nil || len(records) != 0 {
			t.Fatalf("expected removed log skipped, got records=%+v err=%v", records, err)
		}
	})

	t.Run("skip short data", func(t *testing.T) {
		raw := mapper.LogToRawEvent(1, types.Log{
			Address: token,
			Topics:  []common.Hash{mapper.TransferEventTopic, common.BytesToHash(from.Bytes()), common.BytesToHash(to.Bytes())},
			Data:    []byte{1, 2, 3},
		})
		records, err := dec.Decode(ctx, &raw)
		if err != nil || len(records) != 0 {
			t.Fatalf("expected short-data log skipped, got records=%+v err=%v", records, err)
		}
	})
}
