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

// NameERC721Transfer 是 ERC-721 NFT 转账解码器的注册名称。
// NameERC721Transfer is the registry name for the ERC-721 NFT Transfer decoder.
const NameERC721Transfer = "erc721_transfer"

// ERC721TransferExt 保存 ERC-721 转账专属扩展字段（TokenID），挂载在 DecodedRecord.Extension 上。
// ERC721TransferExt carries ERC-721-specific metadata (TokenID) attached to DecodedRecord.Extension.
type ERC721TransferExt struct {
	// NFT 的 uint256 tokenId 十进制字符串。
	// Decimal string representation of the NFT tokenId.
	TokenID string
}

// 编译期断言，确保 ERC721TransferDecoder 完整实现 ports.Decoder 接口。
// Compile-time check ensuring ERC721TransferDecoder implements ports.Decoder.
var _ ports.Decoder = (*ERC721TransferDecoder)(nil)

// ERC721TransferDecoder 解码标准 EVM ERC-721 Transfer(address,address,uint256) 日志（4 个 topic）。
// ERC721TransferDecoder decodes standard EVM ERC-721 Transfer(address,address,uint256) logs (4 topics).
type ERC721TransferDecoder struct{}

// NewERC721TransferDecoder 创建 ERC-721 Transfer v1 解码器实例。
// NewERC721TransferDecoder constructs an ERC-721 Transfer v1 decoder instance.
func NewERC721TransferDecoder() *ERC721TransferDecoder { return &ERC721TransferDecoder{} }

// Name 返回解码器名称 "erc721_transfer"。
// Name returns the decoder name "erc721_transfer".
func (d *ERC721TransferDecoder) Name() string { return NameERC721Transfer }

// Version 返回解码器版本号 "v1"。
// Version returns the decoder version string "v1".
func (d *ERC721TransferDecoder) Version() string { return VersionV1 }

// ChainType 返回所属链家族 evm。
// ChainType returns the chain type evm.
func (d *ERC721TransferDecoder) ChainType() model.ChainType { return model.ChainTypeEVM }

// SupportedTypes 返回与 ERC-20 相同的 Transfer Topic[0]，使双任务共享同一次 RPC FilterLogs 拉取。
// SupportedTypes returns the same Transfer Topic[0] as ERC-20 so both tasks share one RPC FilterLogs fetch.
func (d *ERC721TransferDecoder) SupportedTypes() []string {
	return []string{strings.ToLower(mapper.TransferEventTopic.Hex())}
}

// Decode 将 4 个 topic 的 ERC-721 Transfer 日志解码为统一转账记录；自动跳过 ERC-20（3 个 topic）与 Removed 日志。
// Decode parses a 4-topic ERC-721 Transfer log into a DecodedRecord, skipping ERC-20 (3 topics) and removed logs.
func (d *ERC721TransferDecoder) Decode(_ context.Context, event *model.RawEvent) ([]model.DecodedRecord, error) {
	if event == nil || event.ChainType != model.ChainTypeEVM {
		return nil, nil
	}
	payload, ok := event.Payload.(*mapper.LogPayload)
	if !ok || payload == nil || payload.Removed {
		return nil, nil
	}

	transferTopic := strings.ToLower(mapper.TransferEventTopic.Hex())
	// 标准 ERC-721 Transfer 恰好有 4 个 topic: [signature, from, to, tokenId]；ERC-20 只有 3 个 topic 会被跳过。
	// Standard ERC-721 Transfer has 4 topics [signature, from, to, tokenId]; 3-topic ERC-20 logs are skipped.
	if len(payload.Topics) != 4 || strings.ToLower(payload.Topics[0]) != transferTopic {
		return nil, nil
	}

	// topic[1] 是 from，topic[2] 是 to，topic[3] 是被索引的 NFT tokenId（uint256）。
	// topic[1] is from, topic[2] is to, and topic[3] encodes the indexed uint256 tokenId.
	from := strings.ToLower(common.BytesToAddress(common.FromHex(payload.Topics[1])).Hex())
	to := strings.ToLower(common.BytesToAddress(common.FromHex(payload.Topics[2])).Hex())
	tokenID := new(big.Int).SetBytes(common.FromHex(payload.Topics[3]))

	return []model.DecodedRecord{
		{
			Kind:       NameERC721Transfer,
			DecoderKey: "evm/" + NameERC721Transfer + "@" + VersionV1,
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
				// 单条 ERC-721 Transfer 事件代表转移 1 枚 NFT，具体编号保存在 Extension.TokenID 中。
				// Each ERC-721 Transfer represents 1 NFT moved; its token ID is stored in Extension.TokenID.
				Amount:         big.NewInt(1),
				TransferType:   model.TransferTypeNFT,
				DecoderName:    NameERC721Transfer,
				DecoderVersion: VersionV1,
			},
			Extension: &ERC721TransferExt{
				TokenID: tokenID.String(),
			},
		},
	}, nil
}
