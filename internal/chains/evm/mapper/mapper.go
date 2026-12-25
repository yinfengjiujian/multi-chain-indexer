package mapper

import (
	"strconv"
	"strings"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
)

// TransferEventTopic 是标准 ERC-20/ERC-721 Transfer 事件签名 keccak256("Transfer(address,address,uint256)")。
// TransferEventTopic is the keccak256 signature for Transfer(address,address,uint256).
var TransferEventTopic = common.HexToHash("0xddf252ad1be2c89b69c2b068fc378daa952ba7f163c4a11628f55a4df523b3ef")

// LogPayload 保留 EVM 日志的原生 Topic 与 Data 字段，作为 model.RawEvent.Payload 供解码器消费。
// LogPayload holds native EVM log topics and data as model.RawEvent.Payload for downstream decoders.
type LogPayload struct {
	// 日志 Topics 数组（小写 0x... 十六进制字符串）。
	// Log topic strings (lowercased hex).
	Topics []string
	// 日志非索引字节数据（已做深拷贝）。
	// Copied non-indexed log data bytes.
	Data []byte
	// 是否被节点标记为分叉作废日志。
	// Whether the log was removed by a reorg.
	Removed bool
}

// HeaderToRawBlock 将 go-ethereum 区块头转换为平台统一的 model.RawBlock。
// HeaderToRawBlock converts a go-ethereum block header into a platform-unified model.RawBlock.
func HeaderToRawBlock(chainNetworkID uint64, h *types.Header) model.RawBlock {
	var height uint64
	if h.Number != nil {
		height = h.Number.Uint64()
	}
	return model.RawBlock{
		ChainNetworkID: chainNetworkID,
		ChainType:      model.ChainTypeEVM,
		Height:         height,
		Hash:           strings.ToLower(h.Hash().Hex()),
		ParentHash:     strings.ToLower(h.ParentHash.Hex()),
		Timestamp:      h.Time,
		Finality:       model.FinalityConfirmed,
	}
}

// LogToRawEvent 将 go-ethereum types.Log 转换为平台统一的 model.RawEvent，并提取常用参与地址。
// LogToRawEvent converts a go-ethereum types.Log into a model.RawEvent and extracts indexed participant addresses.
func LogToRawEvent(chainNetworkID uint64, l types.Log) model.RawEvent {
	topics := make([]string, len(l.Topics))
	for i, t := range l.Topics {
		topics[i] = strings.ToLower(t.Hex())
	}

	var topic0 string
	if len(topics) > 0 {
		topic0 = topics[0]
	}

	// 对于标准 Transfer 事件，提前提取 from/to 放入 Participants 供 AddressScope O(1) 通用判定。
	// For standard Transfer events, pre-populate Participants with from/to for generic AddressScope matching.
	var participants []string
	if len(l.Topics) >= 3 && l.Topics[0] == TransferEventTopic {
		participants = []string{
			strings.ToLower(common.BytesToAddress(l.Topics[1].Bytes()).Hex()),
			strings.ToLower(common.BytesToAddress(l.Topics[2].Bytes()).Hex()),
		}
	}

	dataCopy := make([]byte, len(l.Data))
	copy(dataCopy, l.Data)

	return model.RawEvent{
		ChainNetworkID: chainNetworkID,
		ChainType:      model.ChainTypeEVM,
		BlockHeight:    l.BlockNumber,
		BlockHash:      strings.ToLower(l.BlockHash.Hex()),
		TxHash:         strings.ToLower(l.TxHash.Hex()),
		TxIndex:        l.TxIndex,
		EventIndex:     strconv.FormatUint(uint64(l.Index), 10),
		ContractAddr:   strings.ToLower(l.Address.Hex()),
		Participants:   participants,
		TopicOrType:    topic0,
		Payload: &LogPayload{
			Topics:  topics,
			Data:    dataCopy,
			Removed: l.Removed,
		},
	}
}
