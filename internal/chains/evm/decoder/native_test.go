package decoder

import (
	"context"
	"math/big"
	"testing"

	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
)

// TestNativeTransferDecoder 验证成功非零原生转账解码以及跳过失败/零金额/部署交易。
// TestNativeTransferDecoder verifies native transfer decoding and skipping failed, zero-value, and contract-creation txs.
func TestNativeTransferDecoder(t *testing.T) {
	ctx := context.Background()
	dec := NewNativeTransferDecoder()

	t.Run("valid native transfer", func(t *testing.T) {
		val := big.NewInt(500000000000000000) // 0.5 ETH
		ev := &model.RawEvent{
			ChainNetworkID: 1,
			ChainType:      model.ChainTypeEVM,
			BlockHeight:    100,
			TxHash:         "0xtxnative",
			TxIndex:        3,
			TopicOrType:    TopicNativeTransfer,
			Payload: &NativeTransferPayload{
				From:    "0xAAAA",
				To:      "0xBBBB",
				Value:   val,
				Success: true,
			},
		}
		records, err := dec.Decode(ctx, ev)
		if err != nil || len(records) != 1 || records[0].Transfer == nil {
			t.Fatalf("expected 1 native transfer, got records=%+v err=%v", records, err)
		}
		tr := records[0].Transfer
		if tr.TokenAddress != model.NativeTokenAddress || tr.TransferType != model.TransferTypeNative || tr.EventIndex != "tx" {
			t.Fatalf("unexpected native metadata: %+v", tr)
		}
		if tr.FromAddress != "0xaaaa" || tr.ToAddress != "0xbbbb" || tr.Amount.Cmp(val) != 0 {
			t.Fatalf("unexpected native transfer values: %+v", tr)
		}
	})

	t.Run("skip failed, zero, and creation", func(t *testing.T) {
		cases := []*NativeTransferPayload{
			{From: "0x1", To: "0x2", Value: big.NewInt(1), Success: false},
			{From: "0x1", To: "0x2", Value: big.NewInt(0), Success: true},
			{From: "0x1", To: "", Value: big.NewInt(10), Success: true},
		}
		for i, p := range cases {
			recs, err := dec.Decode(ctx, &model.RawEvent{ChainType: model.ChainTypeEVM, Payload: p})
			if err != nil || len(recs) != 0 {
				t.Fatalf("case %d expected skip, got recs=%+v err=%v", i, recs, err)
			}
		}
	})
}
