package decoder

import (
	"context"
	"fmt"
	"math/big"
	"strings"

	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/ports"
)

const (
	// TopicSPLTransfer 是 SPL Token（含 Token-2022）转账指令的内部事件标识。
	// TopicSPLTransfer is the internal event type for SPL Token transfers.
	TopicSPLTransfer = "solana:spl_transfer"
	// TopicNativeSOL 是原生 SOL System Program 转账的内部事件标识。
	// TopicNativeSOL is the internal event type for native SOL transfers.
	TopicNativeSOL = "solana:native_transfer"
)

// 编译期断言，确保解码器完整实现 ports.Decoder 接口。
// Compile-time checks verifying Solana decoders satisfy ports.Decoder.
var (
	_ ports.Decoder = (*SPLTransferDecoder)(nil)
	_ ports.Decoder = (*SOLTransferDecoder)(nil)
)

// SPLTransferPayload 封装已从 jsonParsed 指令提取的 SPL Token 转账字段（严格保留 Base58 大小写）。
// SPLTransferPayload carries parsed SPL Token transfer fields preserving Base58 casing.
type SPLTransferPayload struct {
	// 代币 Mint 地址（Base58，大小写敏感）。
	// Token mint address (case-sensitive Base58).
	Mint string
	// 转出方账户/所有者地址（Base58）。
	// Source account or authority address.
	From string
	// 接收方账户地址（Base58）。
	// Destination account address.
	To string
	// 最小单位整数金额（*big.Int）。
	// Exact base-unit transfer amount.
	Amount *big.Int
}

// NativeSOLPayload 封装原生 SOL System Program transfer 指令字段（单位 lamports，1 SOL = 10^9）。
// NativeSOLPayload carries native SOL transfer fields in lamports (1 SOL = 10^9 lamports).
type NativeSOLPayload struct {
	// 转出方钱包地址（Base58）。
	// Sender public key (Base58).
	From string
	// 接收方钱包地址（Base58）。
	// Recipient public key (Base58).
	To string
	// 转账金额（lamports）。
	// Transfer amount in lamports.
	Lamports *big.Int
}

// SPLTransferDecoder 将 Solana SPL Token / Token-2022 转账解析为统一转账记录。
// SPLTransferDecoder decodes SPL Token transfers into normalized model.DecodedTransfer records.
type SPLTransferDecoder struct{}

// NewSPLTransferDecoder 创建 SPL Token 解码器实例。
// NewSPLTransferDecoder constructs an SPLTransferDecoder.
func NewSPLTransferDecoder() *SPLTransferDecoder { return &SPLTransferDecoder{} }

// Name 返回解码器名称 "spl_transfer"。
// Name returns "spl_transfer".
func (d *SPLTransferDecoder) Name() string { return "spl_transfer" }

// Version 返回解码器版本 "v1"。
// Version returns "v1".
func (d *SPLTransferDecoder) Version() string { return "v1" }

// ChainType 返回固定家族标识 solana。
// ChainType returns model.ChainTypeSolana.
func (d *SPLTransferDecoder) ChainType() model.ChainType { return model.ChainTypeSolana }

// SupportedTypes 返回匹配的 SPL 内部事件标识。
// SupportedTypes returns the SPL transfer topic identifier.
func (d *SPLTransferDecoder) SupportedTypes() []string { return []string{TopicSPLTransfer} }

// Decode 解析单条 SPL 转账事件；非 SPL 事件或零金额静默返回 (nil, nil)。
// Decode parses a single SPL transfer event, returning (nil, nil) for unrelated event types.
func (d *SPLTransferDecoder) Decode(_ context.Context, event *model.RawEvent) ([]model.DecodedRecord, error) {
	if event == nil {
		return nil, nil
	}
	if event.TopicOrType != "" && !strings.EqualFold(event.TopicOrType, TopicSPLTransfer) {
		return nil, nil
	}
	payload, ok := event.Payload.(*SPLTransferPayload)
	if !ok || payload == nil {
		return nil, nil
	}
	if payload.Amount == nil || payload.Amount.Sign() <= 0 {
		return nil, nil
	}
	mint := strings.TrimSpace(payload.Mint)
	if mint == "" {
		return nil, fmt.Errorf("spl transfer missing mint address")
	}
	return []model.DecodedRecord{{
		Kind:       d.Name(),
		DecoderKey: "solana/spl_transfer@v1",
		Transfer: &model.DecodedTransfer{
			ChainNetworkID: event.ChainNetworkID,
			BlockHeight:    event.BlockHeight,
			BlockHash:      event.BlockHash,
			TxHash:         event.TxHash,
			TxIndex:        event.TxIndex,
			EventIndex:     event.EventIndex,
			TokenAddress:   mint,
			FromAddress:    strings.TrimSpace(payload.From),
			ToAddress:      strings.TrimSpace(payload.To),
			Amount:         new(big.Int).Set(payload.Amount),
			TransferType:   model.TransferTypeToken,
			DecoderName:    d.Name(),
			DecoderVersion: d.Version(),
		},
	}}, nil
}

// SOLTransferDecoder 将 Solana 原生 SOL transfer 指令解析为统一 NATIVE 转账记录。
// SOLTransferDecoder decodes native SOL transfers into normalized transfer records.
type SOLTransferDecoder struct{}

// NewSOLTransferDecoder 创建原生 SOL 解码器实例。
// NewSOLTransferDecoder constructs a SOLTransferDecoder.
func NewSOLTransferDecoder() *SOLTransferDecoder { return &SOLTransferDecoder{} }

// Name 返回解码器名称 "native_transfer"。
// Name returns "native_transfer".
func (d *SOLTransferDecoder) Name() string { return "native_transfer" }

// Version 返回解码器版本 "v1"。
// Version returns "v1".
func (d *SOLTransferDecoder) Version() string { return "v1" }

// ChainType 返回固定家族标识 solana。
// ChainType returns model.ChainTypeSolana.
func (d *SOLTransferDecoder) ChainType() model.ChainType { return model.ChainTypeSolana }

// SupportedTypes 返回匹配的原生 SOL 内部事件标识。
// SupportedTypes returns the native SOL topic identifier.
func (d *SOLTransferDecoder) SupportedTypes() []string { return []string{TopicNativeSOL} }

// Decode 解析单条原生 SOL 转账事件；非原生 SOL 事件或零金额静默返回 (nil, nil)。
// Decode parses a native SOL transfer event, returning (nil, nil) for unrelated types or zero amounts.
func (d *SOLTransferDecoder) Decode(_ context.Context, event *model.RawEvent) ([]model.DecodedRecord, error) {
	if event == nil {
		return nil, nil
	}
	if event.TopicOrType != "" && !strings.EqualFold(event.TopicOrType, TopicNativeSOL) {
		return nil, nil
	}
	payload, ok := event.Payload.(*NativeSOLPayload)
	if !ok || payload == nil {
		return nil, nil
	}
	if payload.Lamports == nil || payload.Lamports.Sign() <= 0 {
		return nil, nil
	}
	return []model.DecodedRecord{{
		Kind:       d.Name(),
		DecoderKey: "solana/native_transfer@v1",
		Transfer: &model.DecodedTransfer{
			ChainNetworkID: event.ChainNetworkID,
			BlockHeight:    event.BlockHeight,
			BlockHash:      event.BlockHash,
			TxHash:         event.TxHash,
			TxIndex:        event.TxIndex,
			EventIndex:     event.EventIndex,
			TokenAddress:   model.NativeTokenAddress,
			FromAddress:    strings.TrimSpace(payload.From),
			ToAddress:      strings.TrimSpace(payload.To),
			Amount:         new(big.Int).Set(payload.Lamports),
			TransferType:   model.TransferTypeNative,
			DecoderName:    d.Name(),
			DecoderVersion: d.Version(),
		},
	}}, nil
}
