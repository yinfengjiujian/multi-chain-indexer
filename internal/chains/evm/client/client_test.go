package client

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yinfengjiujian/multi-chain-indexer/internal/chains/evm/decoder"
	coreerrors "github.com/yinfengjiujian/multi-chain-indexer/internal/core/errors"
)

// TestClassifyAndRetry 验证错误分类、可重试退避以及遇到范围超限错误时不空等重试。
// TestClassifyAndRetry verifies error classification, backoff retries, and non-retry on range-limit errors.
func TestClassifyAndRetry(t *testing.T) {
	if err := ClassifyRPCError(errors.New("query returned more than 10000 results")); !errors.Is(err, coreerrors.ErrRangeTooLarge) {
		t.Fatalf("expected ErrRangeTooLarge, got %v", err)
	}
	if err := ClassifyRPCError(errors.New("HTTP 429 Too Many Requests")); !errors.Is(err, coreerrors.ErrRetryable) {
		t.Fatalf("expected ErrRetryable, got %v", err)
	}

	var attempts atomic.Int32
	err := DoWithRetry(context.Background(), RetryConfig{
		MaxRetries: 3,
		BaseDelay:  time.Millisecond,
		MaxDelay:   5 * time.Millisecond,
	}, func(context.Context) error {
		if attempts.Add(1) < 3 {
			return errors.New("429 rate limit")
		}
		return nil
	})
	if err != nil || attempts.Load() != 3 {
		t.Fatalf("expected success on 3rd attempt, got attempts=%d err=%v", attempts.Load(), err)
	}

	// ErrRangeTooLarge 应直接返回给上层二分拆批，不应重复重试。
	// ErrRangeTooLarge must return immediately for bisection without retrying.
	attempts.Store(0)
	err = DoWithRetry(context.Background(), RetryConfig{
		MaxRetries: 3,
		BaseDelay:  time.Millisecond,
		MaxDelay:   5 * time.Millisecond,
	}, func(context.Context) error {
		attempts.Add(1)
		return errors.New("block range exceeded")
	})
	if !errors.Is(err, coreerrors.ErrRangeTooLarge) || attempts.Load() != 1 {
		t.Fatalf("expected immediate ErrRangeTooLarge on attempt 1, got attempts=%d err=%v", attempts.Load(), err)
	}
}

// TestEVMClientWithMockRPC 使用本地 httptest JSON-RPC 服务验证身份查询、finalized 高度与批量拉头。
// TestEVMClientWithMockRPC verifies NetworkIdentity, FinalizedHeight, and BatchHeaders against a mock JSON-RPC server.
func TestEVMClientWithMockRPC(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var raw json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")

		handleOne := func(req struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
			Params []any  `json:"params"`
		}) map[string]any {
			switch req.Method {
			case "eth_chainId":
				return map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": "0xaa36a7"} // 11155111
			case "eth_getBlockByNumber":
				tag := req.Params[0].(string)
				switch tag {
				case "0x0":
					return map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"number": "0x0", "hash": "0xgenesis", "parentHash": "0x0", "timestamp": "0x64"}}
				case "finalized":
					return map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"number": "0x50", "hash": "0xfin", "parentHash": "0xprev", "timestamp": "0x100"}}
				default:
					return map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"number": tag, "hash": "0xh_" + tag, "parentHash": "0xp_" + tag, "timestamp": "0x10"}}
				}
			default:
				return map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32601, "message": "method not found"}}
			}
		}

		// 兼容单请求与 JSON-RPC Batch 数组请求。
		// Handle both single JSON-RPC objects and batch arrays.
		if len(raw) > 0 && raw[0] == '[' {
			var reqs []struct {
				ID     any    `json:"id"`
				Method string `json:"method"`
				Params []any  `json:"params"`
			}
			_ = json.Unmarshal(raw, &reqs)
			resp := make([]map[string]any, 0, len(reqs))
			for _, req := range reqs {
				resp = append(resp, handleOne(req))
			}
			_ = json.NewEncoder(w).Encode(resp)
			return
		}
		var req struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
			Params []any  `json:"params"`
		}
		_ = json.Unmarshal(raw, &req)
		_ = json.NewEncoder(w).Encode(handleOne(req))
	}))
	defer srv.Close()

	c, err := Dial(context.Background(), srv.URL, Options{
		Network:        "ethereum-sepolia",
		ChainNetworkID: 7,
		RPCTimeout:     2 * time.Second,
		Retry:          RetryConfig{MaxRetries: 1, BaseDelay: time.Millisecond, MaxDelay: 5 * time.Millisecond},
	})
	if err != nil {
		t.Fatalf("Dial failed: %v", err)
	}
	defer func() { _ = c.Close() }()

	ident, err := c.NetworkIdentity(context.Background())
	if err != nil {
		t.Fatalf("NetworkIdentity failed: %v", err)
	}
	if ident.NativeChainID != "11155111" || ident.GenesisHash != "0xgenesis" {
		t.Fatalf("unexpected identity: %+v", ident)
	}

	fin, err := c.FinalizedHeight(context.Background())
	if err != nil || fin != 80 {
		t.Fatalf("expected finalized=80, got %d err=%v", fin, err)
	}

	blocks, err := c.BatchHeaders(context.Background(), 10, 12)
	if err != nil || len(blocks) != 3 {
		t.Fatalf("expected 3 batched blocks, got len=%d err=%v", len(blocks), err)
	}
	if blocks[0].Height != 10 || blocks[0].Hash != "0xh_0xa" || blocks[2].Height != 12 || blocks[2].ChainNetworkID != 7 {
		t.Fatalf("unexpected blocks: %+v", blocks)
	}
}

// TestBatchNativeTxEvents 验证原生 ETH 批量扫描会跳过合约部署、零金额调用与 revert 失败交易。
// TestBatchNativeTxEvents verifies BatchNativeTxEvents skips contract creations, zero-value calls, and reverted txs.
func TestBatchNativeTxEvents(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var reqs []struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
			Params []any  `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&reqs); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		resp := make([]map[string]any, 0, len(reqs))
		for _, req := range reqs {
			switch req.Method {
			case "eth_getBlockByNumber":
				// 仅在显式请求完整交易（params[1]==true）时返回交易数组。
				// Return full transaction objects only when params[1]==true.
				txs := []map[string]any{
					{"hash": "0xOK", "from": "0xAAA", "to": "0xBBB", "value": "0xde0b6b3a7640000", "transactionIndex": "0x0"},
					{"hash": "0xREV", "from": "0xAAA", "to": "0xCCC", "value": "0x1", "transactionIndex": "0x1"},
					{"hash": "0xZERO", "from": "0xAAA", "to": "0xDDD", "value": "0x0", "transactionIndex": "0x2"},
					{"hash": "0xCREATE", "from": "0xAAA", "to": nil, "value": "0x5", "transactionIndex": "0x3"},
				}
				resp = append(resp, map[string]any{
					"jsonrpc": "2.0", "id": req.ID,
					"result": map[string]any{"number": req.Params[0], "hash": "0xBLK100", "transactions": txs},
				})
			case "eth_getTransactionReceipt":
				txHash := req.Params[0].(string)
				status := "0x0"
				if txHash == "0xok" {
					status = "0x1"
				}
				resp = append(resp, map[string]any{
					"jsonrpc": "2.0", "id": req.ID,
					"result": map[string]any{"status": status},
				})
			default:
				resp = append(resp, map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32601, "message": "unexpected method"}})
			}
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	c, err := Dial(context.Background(), srv.URL, Options{
		Network:        "ethereum-sepolia",
		ChainNetworkID: 7,
		RPCTimeout:     2 * time.Second,
		Retry:          RetryConfig{MaxRetries: 0, BaseDelay: time.Millisecond, MaxDelay: 5 * time.Millisecond},
	})
	if err != nil {
		t.Fatalf("Dial failed: %v", err)
	}
	defer func() { _ = c.Close() }()

	events, err := c.BatchNativeTxEvents(context.Background(), 100, 100)
	if err != nil {
		t.Fatalf("BatchNativeTxEvents failed: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("expected exactly 1 successful native transfer, got %d: %+v", len(events), events)
	}
	ev := events[0]
	if ev.TopicOrType != decoder.TopicNativeTransfer || ev.TxHash != "0xok" || ev.EventIndex != "tx" || ev.BlockHash != "0xblk100" {
		t.Fatalf("unexpected raw event envelope: %+v", ev)
	}
	pay, ok := ev.Payload.(*decoder.NativeTransferPayload)
	if !ok || !pay.Success || pay.From != "0xaaa" || pay.To != "0xbbb" || pay.Value.String() != "1000000000000000000" {
		t.Fatalf("unexpected native payload: %+v", pay)
	}
}
