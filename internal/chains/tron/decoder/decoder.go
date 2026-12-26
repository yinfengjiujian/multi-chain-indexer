package decoder

import (
	"context"
	"encoding/hex"
	"fmt"
	"math/big"
	"strings"

	tronaddr "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/tron/address"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/ports"
)

const (
	// TopicTRC20Transfer 是标准 TRC-20 Transfer(address,address,uint256) 事件签名哈希（无 0x 前缀）。
	// TopicTRC20Transfer is the canonical TRC-20 Transfer(address,address,uint256) topic0 without 0x prefix.
	TopicTRC20Transfer = "ddf252ad1be2c89b69c2b068fc378daa952ba7f163c4a11628f55a4df523b3ef"
	// TopicNativeTRX 是原生 TRX TransferContract 交易的统一内部事件标识。
	// TopicNativeTRX is the internal topic identifier for native TRX TransferContract transactions.
	TopicNativeTRX = "tron:native_transfer"
)

// 编译期断言，确保解码器完整实现 ports.Decoder 接口。
// Compile-time checks ensuring TRON decoders implement ports.Decoder.
var (
	_ ports.Decoder = (*TRC20TransferDecoder)(nil)
	_ ports.Decoder = (*TRXTransferDecoder)(nil)
)

// TRC20ParsedPayload 封装 TronGrid /v1/contracts/{addr}/events 返回的已解析 Transfer 事件字段。
// TRC20ParsedPayload carries pre-decoded Transfer fields from TronGrid's contract events API.
type TRC20ParsedPayload struct {
	// 发出事件的 TRC-20 合约地址（Base58 T...）。
	// Emitting TRC-20 contract address.
	ContractAddress string
	// 发送方地址（20 字节 0x hex、41 hex 或 Base58 T...）。
	// Sender address.
	From string
	// 接收方地址（20 字节 0x hex、41 hex 或 Base58 T...）。
	// Recipient address.
	To string
	// 最小单位精确金额（*big.Int）。
	// Exact base-unit transfer amount.
	Amount *big.Int
}

// TRC20LogPayload 封装波场单条 TRC-20 原始日志字段（供 Decoder 解析）。
// TRC20LogPayload carries raw TVM log fields passed to TRC20TransferDecoder.
type TRC20LogPayload struct {
	// 发出事件的合约地址（20 字节或 41 前缀 hex，或 Base58 T...）。
	// Contract address emitting the log.
	ContractAddress string
	// 主题列表（无 0x 前缀）。
	// Indexed log topics without 0x prefix.
	Topics []string
	// ABI 编码的非索引数据（无 0x 前缀）。
	// Hex-encoded non-indexed log data without 0x prefix.
	Data string
}

// NativeTRXPayload 封装波场原生 TransferContract 转账原始字段。
// NativeTRXPayload carries raw native TRX TransferContract fields passed to TRXTransferDecoder.
type NativeTRXPayload struct {
	// 发送方地址（41 hex 或 Base58 T...）。
	// Sender address.
	From string
	// 接收方地址（41 hex 或 Base58 T...）。
	// Recipient address.
	To string
	// 转账金额（最小单位 sun，1 TRX = 10^6 sun）。
	// Transfer amount in sun (1 TRX = 10^6 sun).
	Amount *big.Int
}

// TRC20TransferDecoder 将波场标准 TRC-20 Transfer 日志解析为跨链统一转账记录。
// TRC20TransferDecoder decodes TRON TRC-20 Transfer logs into normalized model.DecodedTransfer records.
type TRC20TransferDecoder struct{}

// NewTRC20TransferDecoder 创建 TRC-20 解码器实例。
// NewTRC20TransferDecoder constructs a TRC20TransferDecoder.
func NewTRC20TransferDecoder() *TRC20TransferDecoder { return &TRC20TransferDecoder{} }

// Name 返回解码器名称 "trc20_transfer"。
// Name returns "trc20_transfer".
func (d *TRC20TransferDecoder) Name() string { return "trc20_transfer" }

// Version 返回解码器版本 "v1"。
// Version returns "v1".
func (d *TRC20TransferDecoder) Version() string { return "v1" }

// ChainType 返回固定家族标识 tron。
// ChainType returns model.ChainTypeTRON.
func (d *TRC20TransferDecoder) ChainType() model.ChainType { return model.ChainTypeTRON }

// SupportedTypes 返回匹配的事件 Topic 列表。
// SupportedTypes returns the TRC-20 Transfer topic0 list.
func (d *TRC20TransferDecoder) SupportedTypes() []string { return []string{TopicTRC20Transfer} }

// Decode 解析单条 TRC-20 Transfer 日志；非 TRC-20 日志或非 3-topic 日志（如原生 TRX / NFT）直接跳过。
// Decode parses a TRC-20 Transfer event log, returning (nil, nil) for unrelated event types and preserving Base58 casing.
func (d *TRC20TransferDecoder) Decode(_ context.Context, event *model.RawEvent) ([]model.DecodedRecord, error) {
	if event == nil {
		return nil, nil
	}
	if event.TopicOrType != "" && !strings.EqualFold(strings.TrimPrefix(event.TopicOrType, "0x"), TopicTRC20Transfer) {
		return nil, nil
	}
	if parsed, ok := event.Payload.(*TRC20ParsedPayload); ok && parsed != nil {
		if parsed.Amount == nil {
			return nil, nil
		}
		return []model.DecodedRecord{{
			Kind:       d.Name(),
			DecoderKey: "tron/trc20_transfer@v1",
			Transfer: &model.DecodedTransfer{
				ChainNetworkID: event.ChainNetworkID,
				BlockHeight:    event.BlockHeight,
				BlockHash:      event.BlockHash,
				TxHash:         event.TxHash,
				TxIndex:        event.TxIndex,
				EventIndex:     event.EventIndex,
				TokenAddress:   tronaddr.Normalize(parsed.ContractAddress),
				FromAddress:    tronaddr.Normalize(parsed.From),
				ToAddress:      tronaddr.Normalize(parsed.To),
				Amount:         new(big.Int).Set(parsed.Amount),
				TransferType:   model.TransferTypeToken,
				DecoderName:    d.Name(),
				DecoderVersion: d.Version(),
			},
		}}, nil
	}
	payload, ok := event.Payload.(*TRC20LogPayload)
	if !ok || payload == nil {
		return nil, nil
	}
	if len(payload.Topics) != 3 {
		return nil, nil
	}
	if strings.ToLower(strings.TrimPrefix(payload.Topics[0], "0x")) != TopicTRC20Transfer {
		return nil, nil
	}
	fromB58, err := tronaddr.TopicToBase58(payload.Topics[1])
	if err != nil {
		return nil, fmt.Errorf("decode trc20 from topic: %w", err)
	}
	toB58, err := tronaddr.TopicToBase58(payload.Topics[2])
	if err != nil {
		return nil, fmt.Errorf("decode trc20 to topic: %w", err)
	}
	tokenB58 := tronaddr.Normalize(payload.ContractAddress)
	dataHex := strings.TrimPrefix(strings.TrimSpace(payload.Data), "0x")
	if len(dataHex) == 0 {
		return nil, nil
	}
	dataBytes, err := hex.DecodeString(dataHex)
	if err != nil || len(dataBytes) < 32 {
		return nil, fmt.Errorf("invalid trc20 transfer data length")
	}
	amount := new(big.Int).SetBytes(dataBytes[:32])
	return []model.DecodedRecord{{
		Kind:       d.Name(),
		DecoderKey: "tron/trc20_transfer@v1",
		Transfer: &model.DecodedTransfer{
			ChainNetworkID: event.ChainNetworkID,
			BlockHeight:    event.BlockHeight,
			BlockHash:      event.BlockHash,
			TxHash:         event.TxHash,
			TxIndex:        event.TxIndex,
			EventIndex:     event.EventIndex,
			TokenAddress:   tokenB58,
			FromAddress:    fromB58,
			ToAddress:      toB58,
			Amount:         amount,
			TransferType:   model.TransferTypeToken,
			DecoderName:    d.Name(),
			DecoderVersion: d.Version(),
		},
	}}, nil
}

// TRXTransferDecoder 将波场原生 TransferContract 交易解析为跨链统一 NATIVE 转账记录。
// TRXTransferDecoder decodes native TRX TransferContract transactions into normalized transfer records.
type TRXTransferDecoder struct{}

// NewTRXTransferDecoder 创建原生 TRX 解码器实例。
// NewTRXTransferDecoder constructs a TRXTransferDecoder.
func NewTRXTransferDecoder() *TRXTransferDecoder { return &TRXTransferDecoder{} }

// Name 返回解码器名称 "native_transfer"。
// Name returns "native_transfer".
func (d *TRXTransferDecoder) Name() string { return "native_transfer" }

// Version 返回解码器版本 "v1"。
// Version returns "v1".
func (d *TRXTransferDecoder) Version() string { return "v1" }

// ChainType 返回固定家族标识 tron。
// ChainType returns model.ChainTypeTRON.
func (d *TRXTransferDecoder) ChainType() model.ChainType { return model.ChainTypeTRON }

// SupportedTypes 返回匹配的原生 TRX 内部事件标识。
// SupportedTypes returns the native TRX internal event type list.
func (d *TRXTransferDecoder) SupportedTypes() []string { return []string{TopicNativeTRX} }

// Decode 解析单笔原生 TRX 转账事件；非原生 TRX 事件或 0 金额转账直接跳过（保留 Base58 大小写）。
// Decode parses a native TRX transfer payload, returning (nil, nil) for unrelated event types or zero amounts.
func (d *TRXTransferDecoder) Decode(_ context.Context, event *model.RawEvent) ([]model.DecodedRecord, error) {
	if event == nil {
		return nil, nil
	}
	if event.TopicOrType != "" && !strings.EqualFold(event.TopicOrType, TopicNativeTRX) {
		return nil, nil
	}
	payload, ok := event.Payload.(*NativeTRXPayload)
	if !ok || payload == nil {
		return nil, nil
	}
	if payload.Amount == nil || payload.Amount.Sign() <= 0 {
		return nil, nil
	}
	return []model.DecodedRecord{{
		Kind:       d.Name(),
		DecoderKey: "tron/native_transfer@v1",
		Transfer: &model.DecodedTransfer{
			ChainNetworkID: event.ChainNetworkID,
			BlockHeight:    event.BlockHeight,
			BlockHash:      event.BlockHash,
			TxHash:         event.TxHash,
			TxIndex:        event.TxIndex,
			EventIndex:     event.EventIndex,
			TokenAddress:   model.NativeTokenAddress,
			FromAddress:    tronaddr.Normalize(payload.From),
			ToAddress:      tronaddr.Normalize(payload.To),
			Amount:         new(big.Int).Set(payload.Amount),
			TransferType:   model.TransferTypeNative,
			DecoderName:    d.Name(),
			DecoderVersion: d.Version(),
		},
	}}, nil
}
