package mapper

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
)

// TestHeaderToRawBlock 验证区块头映射结果与哈希小写归一化。
// TestHeaderToRawBlock verifies header conversion and lowercase hash normalization.
func TestHeaderToRawBlock(t *testing.T) {
	h := &types.Header{
		Number:     big.NewInt(12345),
		ParentHash: common.HexToHash("0xABCDEF"),
		Time:       1700000000,
	}
	rb := HeaderToRawBlock(7, h)
	if rb.ChainNetworkID != 7 || rb.ChainType != model.ChainTypeEVM || rb.Height != 12345 {
		t.Fatalf("unexpected raw block identity/height: %+v", rb)
	}
	if rb.ParentHash != "0x0000000000000000000000000000000000000000000000000000000000abcdef" {
		t.Fatalf("unexpected parentHash: %q", rb.ParentHash)
	}
	if rb.Timestamp != 1700000000 || rb.Finality != model.FinalityConfirmed {
		t.Fatalf("unexpected timestamp/finality: %+v", rb)
	}
}

// TestLogToRawEvent 验证 Transfer 日志提取参与方且 Data 执行防御性拷贝。
// TestLogToRawEvent verifies Transfer participant extraction and defensive Data cloning.
func TestLogToRawEvent(t *testing.T) {
	from := common.HexToAddress("0x1111111111111111111111111111111111111111")
	to := common.HexToAddress("0x2222222222222222222222222222222222222222")
	token := common.HexToAddress("0xAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA")
	data := make([]byte, 32)
	data[31] = 42

	l := types.Log{
		Address:     token,
		Topics:      []common.Hash{TransferEventTopic, common.BytesToHash(from.Bytes()), common.BytesToHash(to.Bytes())},
		Data:        data,
		BlockNumber: 99,
		BlockHash:   common.HexToHash("0x99"),
		TxHash:      common.HexToHash("0x88"),
		TxIndex:     1,
		Index:       3,
	}
	ev := LogToRawEvent(1, l)
	data[31] = 0 // 修改原始切片不应影响 payload

	if ev.EventIndex != "3" || ev.ContractAddr != "0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" {
		t.Fatalf("unexpected event fields: %+v", ev)
	}
	if len(ev.Participants) != 2 || ev.Participants[0] != "0x1111111111111111111111111111111111111111" || ev.Participants[1] != "0x2222222222222222222222222222222222222222" {
		t.Fatalf("unexpected participants: %+v", ev.Participants)
	}
	payload := ev.Payload.(*LogPayload)
	if payload.Data[31] != 42 {
		t.Fatalf("expected defensive data copy with 42, got %d", payload.Data[31])
	}
}
