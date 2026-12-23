package decoder

import (
	"context"
	"math/big"
	"strings"

	"github.com/ethereum/go-ethereum/common"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/chains/evm/mapper"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/ports"
)

const (
	// NameERC20Transfer 是 ERC-20 转账解码器的注册名称。
	// NameERC20Transfer is the registry name for the ERC-20 Transfer decoder.
	NameERC20Transfer = "erc20_transfer"
	// VersionV1 是 ERC-20 转账解码器的初始版本号。
	// VersionV1 is the initial version identifier for the ERC-20 Transfer decoder.
	VersionV1 = "v1"
)

// 编译期断言，确保 ERC20TransferDecoder 实现 ports.Decoder 接口。
// Compile-time check ensuring ERC20TransferDecoder implements ports.Decoder.
var _ ports.Decoder = (*ERC20TransferDecoder)(nil)

// ERC20TransferDecoder 解码标准 EVM ERC-20 Transfer(address,address,uint256) 日志为统一转账记录。
// ERC20TransferDecoder decodes standard EVM ERC-20 Transfer(address,address,uint256) logs into normalized records.
type ERC20TransferDecoder struct{}

// NewERC20TransferDecoder 创建 ERC-20 Transfer v1 解码器实例。
// NewERC20TransferDecoder constructs an ERC-20 Transfer v1 decoder instance.
func NewERC20TransferDecoder() *ERC20TransferDecoder { return &ERC20TransferDecoder{} }

// Name 返回解码器名称。
// Name returns the decoder name.
func (d *ERC20TransferDecoder) Name() string { return NameERC20Transfer }

// Version 返回解码器版本号。
// Version returns the decoder version string.
func (d *ERC20TransferDecoder) Version() string { return VersionV1 }

// ChainType 返回所属链家族 evm。
// ChainType returns the chain type evm.
func (d *ERC20TransferDecoder) ChainType() model.ChainType { return model.ChainTypeEVM }

// SupportedTypes 返回该解码器支持的事件 Topic 列表。
// SupportedTypes returns the list of event topics handled by this decoder.
func (d *ERC20TransferDecoder) SupportedTypes() []string {
	return []string{strings.ToLower(mapper.TransferEventTopic.Hex())}
}

// Decode 将命中的原始 EVM Transfer 日志解码为 model.DecodedRecord；跳过 Removed、ERC-721（4 topics）或数据不足的日志。
// Decode parses a raw EVM Transfer log into a model.DecodedRecord, skipping removed, ERC-721 (4 topics), or short logs.
func (d *ERC20TransferDecoder) Decode(_ context.Context, event *model.RawEvent) ([]model.DecodedRecord, error) {
	if event == nil || event.ChainType != model.ChainTypeEVM {
		return nil, nil
	}
	// 从 raw event 的 Payload 取出 EVM 原生日志结构；若已被标记 Removed（分叉作废）则跳过。
	// Extract native EVM log payload via type assertion; skip logs marked Removed.
	payload, ok := event.Payload.(*mapper.LogPayload)
	if !ok || payload == nil || payload.Removed {
		return nil, nil
	}

	transferTopic := strings.ToLower(mapper.TransferEventTopic.Hex())
	// 标准 ERC-20 Transfer 恰好有 3 个 topic 且 data 至少 32 字节；ERC-721 有 4 个 topic，会被自动跳过。
	// Standard ERC-20 Transfer has exactly 3 topics and >= 32 bytes of data; ERC-721 has 4 topics and is skipped.
	if len(payload.Topics) != 3 || strings.ToLower(payload.Topics[0]) != transferTopic || len(payload.Data) < 32 {
		return nil, nil
	}

	// topic[1] 是补零到 32 字节的 from 地址，topic[2] 是 to 地址；data 前 32 字节是无符号大整数金额。
	// topic[1] is left-padded from, topic[2] is to; the first 32 bytes of data encode the uint256 amount.
	from := strings.ToLower(common.BytesToAddress(common.FromHex(payload.Topics[1])).Hex())
	to := strings.ToLower(common.BytesToAddress(common.FromHex(payload.Topics[2])).Hex())
	amount := new(big.Int).SetBytes(payload.Data[:32])

	return []model.DecodedRecord{
		{
			Kind:       NameERC20Transfer,
			DecoderKey: "evm/" + NameERC20Transfer + "@" + VersionV1,
			Transfer: &model.DecodedTransfer{
				ChainNetworkID: event.ChainNetworkID,
				BlockHeight:    event.BlockHeight,
				BlockHash:      event.BlockHash,
				TxHash:         event.TxHash,
				TxIndex:        event.TxIndex,
				EventIndex:     event.EventIndex,
				TokenAddress:   strings.ToLower(event.ContractAddr),
				FromAddress:    from,
				ToAddress:      to,
				Amount:         amount,
				TransferType:   model.TransferTypeToken,
				DecoderName:    NameERC20Transfer,
				DecoderVersion: VersionV1,
			},
		},
	}, nil
}
