package decoder

import (
	"context"
	"math/big"
	"strings"

	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/ports"
)

const (
	// NameNativeTransfer 是 EVM 原生币转账解码器的注册名称。
	// NameNativeTransfer is the registry name for the EVM native coin transfer decoder.
	NameNativeTransfer = "native_transfer"
	// TopicNativeTransfer 标识携带原生交易载荷的 RawEvent 类型。
	// TopicNativeTransfer identifies RawEvent envelopes carrying native EVM transaction payloads.
	TopicNativeTransfer = "evm:native_transfer"
)

// NativeTransferPayload 封装 EVM 交易外层原生 ETH 转账所需字段（作为 model.RawEvent.Payload）。
// NativeTransferPayload holds outer EVM native transfer fields attached to model.RawEvent.Payload.
type NativeTransferPayload struct {
	// 交易发起方地址（小写 0x...）。
	// Sender address.
	From string
	// 交易接收方地址（小写 0x...，非合约创建）。
	// Recipient address.
	To string
	// 原生币转账金额（wei 最小单位大整数）。
	// Native transfer amount in wei.
	Value *big.Int
	// Receipt 执行是否成功（status == "0x1"）。
	// Whether receipt status succeeded.
	Success bool
}

// 编译期断言，确保 NativeTransferDecoder 实现 ports.Decoder 接口。
// Compile-time check ensuring NativeTransferDecoder implements ports.Decoder.
var _ ports.Decoder = (*NativeTransferDecoder)(nil)

// NativeTransferDecoder 将成功的非零 EVM 原生币（ETH/BNB/MATIC 等）转账交易解码为统一记录。
// NativeTransferDecoder decodes successful non-zero native EVM transfers into normalized records.
type NativeTransferDecoder struct{}

// NewNativeTransferDecoder 创建 native_transfer@v1 解码器实例。
// NewNativeTransferDecoder constructs a native_transfer@v1 decoder instance.
func NewNativeTransferDecoder() *NativeTransferDecoder { return &NativeTransferDecoder{} }

// Name 返回解码器名称 "native_transfer"。
// Name returns the decoder name "native_transfer".
func (d *NativeTransferDecoder) Name() string { return NameNativeTransfer }

// Version 返回解码器版本号 "v1"。
// Version returns the decoder version "v1".
func (d *NativeTransferDecoder) Version() string { return VersionV1 }

// ChainType 返回所属链家族 evm。
// ChainType returns evm.
func (d *NativeTransferDecoder) ChainType() model.ChainType { return model.ChainTypeEVM }

// SupportedTypes 返回原生转账事件类型标识。
// SupportedTypes returns the native transfer topic identifier.
func (d *NativeTransferDecoder) SupportedTypes() []string {
	return []string{TopicNativeTransfer}
}

// Decode 解析成功的非零原生币转账；自动跳过失败交易、零金额调用与合约部署交易（to 为空）。
// Decode emits a NATIVE transfer record for successful non-zero sends, skipping failures, zero-value calls, and contract creations.
func (d *NativeTransferDecoder) Decode(_ context.Context, event *model.RawEvent) ([]model.DecodedRecord, error) {
	if event == nil || event.ChainType != model.ChainTypeEVM {
		return nil, nil
	}
	payload, ok := event.Payload.(*NativeTransferPayload)
	if !ok || payload == nil || !payload.Success {
		return nil, nil
	}
	if payload.To == "" || payload.Value == nil || payload.Value.Sign() <= 0 {
		return nil, nil
	}

	return []model.DecodedRecord{
		{
			Kind:       NameNativeTransfer,
			DecoderKey: "evm/" + NameNativeTransfer + "@" + VersionV1,
			Transfer: &model.DecodedTransfer{
				ChainNetworkID: event.ChainNetworkID,
				BlockHeight:    event.BlockHeight,
				BlockHash:      event.BlockHash,
				TxHash:         event.TxHash,
				TxIndex:        event.TxIndex,
				// 原生币转账固定使用 "tx" 标识，不与 receipt log index 冲突。
				// Native transfers use "tx" as EventIndex so they never collide with log indices.
				EventIndex:     "tx",
				TokenAddress:   model.NativeTokenAddress,
				FromAddress:    strings.ToLower(strings.TrimSpace(payload.From)),
				ToAddress:      strings.ToLower(strings.TrimSpace(payload.To)),
				Amount:         new(big.Int).Set(payload.Value),
				TransferType:   model.TransferTypeNative,
				DecoderName:    NameNativeTransfer,
				DecoderVersion: VersionV1,
			},
		},
	}, nil
}
