package decoder

import (
	"context"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/chains/evm/mapper"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
)

// TestERC721TransferDecoder 验证 4-topic ERC-721 解码以及跳过 ERC-20（3-topic）、Removed 和 nil 事件。
// TestERC721TransferDecoder verifies 4-topic ERC-721 decoding and skipping ERC-20, removed, and nil events.
func TestERC721TransferDecoder(t *testing.T) {
	ctx := context.Background()
	dec := NewERC721TransferDecoder()
	from := common.HexToAddress("0x1111111111111111111111111111111111111111")
	to := common.HexToAddress("0x2222222222222222222222222222222222222222")
	nft := common.HexToAddress("0x4444444444444444444444444444444444444444")
	wantTokenID := big.NewInt(123456)

	t.Run("valid erc721 transfer", func(t *testing.T) {
		raw := mapper.LogToRawEvent(1, types.Log{
			Address: nft,
			Topics: []common.Hash{
				mapper.TransferEventTopic,
				common.BytesToHash(from.Bytes()),
				common.BytesToHash(to.Bytes()),
				common.BigToHash(wantTokenID),
			},
			BlockNumber: 88,
			BlockHash:   common.HexToHash("0xabc"),
			TxHash:      common.HexToHash("0xdef"),
			TxIndex:     1,
			Index:       7,
		})
		records, err := dec.Decode(ctx, &raw)
		if err != nil {
			t.Fatalf("Decode error: %v", err)
		}
		if len(records) != 1 || records[0].Transfer == nil {
			t.Fatalf("expected 1 decoded NFT transfer, got %+v", records)
		}
		tr := records[0].Transfer
		if tr.TransferType != model.TransferTypeNFT || tr.Amount.Cmp(big.NewInt(1)) != 0 {
			t.Fatalf("unexpected transfer type/amount: %+v", tr)
		}
		if tr.FromAddress != "0x1111111111111111111111111111111111111111" || tr.ToAddress != "0x2222222222222222222222222222222222222222" {
			t.Fatalf("unexpected from/to: %+v", tr)
		}
		ext, ok := records[0].Extension.(*ERC721TransferExt)
		if !ok || ext.TokenID != wantTokenID.String() {
			t.Fatalf("unexpected tokenId extension: %+v", records[0].Extension)
		}
	})

	t.Run("skip erc20 3 topics", func(t *testing.T) {
		raw := mapper.LogToRawEvent(1, types.Log{
			Address: nft,
			Topics: []common.Hash{
				mapper.TransferEventTopic,
				common.BytesToHash(from.Bytes()),
				common.BytesToHash(to.Bytes()),
			},
			Data: common.LeftPadBytes(big.NewInt(100).Bytes(), 32),
		})
		records, err := dec.Decode(ctx, &raw)
		if err != nil || len(records) != 0 {
			t.Fatalf("expected ERC-20 log skipped, got records=%+v err=%v", records, err)
		}
	})

	t.Run("skip removed and nil", func(t *testing.T) {
		raw := mapper.LogToRawEvent(1, types.Log{
			Address: nft,
			Topics: []common.Hash{
				mapper.TransferEventTopic,
				common.BytesToHash(from.Bytes()),
				common.BytesToHash(to.Bytes()),
				common.BigToHash(wantTokenID),
			},
			Removed: true,
		})
		if records, err := dec.Decode(ctx, &raw); err != nil || len(records) != 0 {
			t.Fatalf("expected removed log skipped, got records=%+v err=%v", records, err)
		}
		if records, err := dec.Decode(ctx, nil); err != nil || len(records) != 0 {
			t.Fatalf("expected nil event skipped, got records=%+v err=%v", records, err)
		}
	})
}
