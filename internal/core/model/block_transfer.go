package model

import "math/big"

// Block 表示已索引的规范链区块摘要，保存 Hash 与 ParentHash 用于 Reorg 检测。
// Block represents an indexed canonical block summary, storing Hash and ParentHash for reorg detection.
type Block struct {
	Number     uint64 `json:"number"`
	Hash       string `json:"hash"`
	ParentHash string `json:"parentHash"`
	Timestamp  uint64 `json:"timestamp"`
}

// TransferEvent 表示解析后的标准 ERC-20 Transfer(address,address,uint256) 事件记录。
// TransferEvent represents a decoded standard ERC-20 Transfer(address,address,uint256) event record.
type TransferEvent struct {
	BlockNumber uint64   `json:"blockNumber"`
	BlockHash   string   `json:"blockHash"`
	TxHash      string   `json:"txHash"`
	TxIndex     uint     `json:"txIndex"`
	LogIndex    uint     `json:"logIndex"`
	Token       string   `json:"token"`
	From        string   `json:"from"`
	To          string   `json:"to"`
	Amount      *big.Int `json:"-"`
	AmountRaw   string   `json:"amountRaw"`
}

// SyncCursor 记录某一条索引任务的最新已提交区块进度，用于进程重启后断点续扫。
// SyncCursor records the latest committed block progress for an indexing task to support resuming after restarts.
type SyncCursor struct {
	Name        string `json:"name"`
	LastBlock   uint64 `json:"lastBlock"`
	LastHash    string `json:"lastHash"`
	ReorgEvents uint64 `json:"reorgEvents"`
}

// TransferFilter 描述查询 ERC-20 转账记录的筛选与分页参数。
// TransferFilter describes filtering and pagination parameters for querying ERC-20 transfer records.
type TransferFilter struct {
	Address string
	Token   string
	Limit   int
	Offset  int
}
