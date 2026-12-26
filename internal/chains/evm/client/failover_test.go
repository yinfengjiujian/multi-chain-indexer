package client

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/core/types"
	coreerrors "github.com/yinfengjiujian/multi-chain-indexer/internal/core/errors"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
)

// fakeRPCCodedErr 模拟携带 JSON-RPC 错误码的节点错误（如 EIP-4444 或 -32701）。
// fakeRPCCodedErr simulates a JSON-RPC error carrying a numeric error code.
type fakeRPCCodedErr struct {
	code int
	msg  string
}

func (e fakeRPCCodedErr) Error() string  { return e.msg }
func (e fakeRPCCodedErr) ErrorCode() int { return e.code }

// fakeEndpoint 实现 evmEndpoint 最小假节点，用于测试 FailoverClient 冷却与切换策略。
// fakeEndpoint is a minimal controllable evmEndpoint fake for failover unit tests.
type fakeEndpoint struct {
	network   string
	calls     int
	logsFn    func(ctx context.Context, q ethereum.FilterQuery) ([]types.Log, error)
	headersFn func(ctx context.Context, from, to uint64) ([]model.RawBlock, error)
}

func (f *fakeEndpoint) ChainType() model.ChainType { return model.ChainTypeEVM }
func (f *fakeEndpoint) Network() string            { return f.network }
func (f *fakeEndpoint) NetworkIdentity(context.Context) (model.NetworkIdentity, error) {
	return model.NetworkIdentity{ChainType: model.ChainTypeEVM, Network: f.network, NativeChainID: "11155111"}, nil
}
func (f *fakeEndpoint) LatestHeight(context.Context) (uint64, error)    { return 100, nil }
func (f *fakeEndpoint) FinalizedHeight(context.Context) (uint64, error) { return 90, nil }
func (f *fakeEndpoint) BatchHeaders(ctx context.Context, from, to uint64) ([]model.RawBlock, error) {
	f.calls++
	if f.headersFn != nil {
		return f.headersFn(ctx, from, to)
	}
	return []model.RawBlock{{Height: from, Hash: "0xabc"}}, nil
}
func (f *fakeEndpoint) FilterLogs(ctx context.Context, q ethereum.FilterQuery) ([]types.Log, error) {
	f.calls++
	if f.logsFn != nil {
		return f.logsFn(ctx, q)
	}
	return nil, nil
}
func (f *fakeEndpoint) BatchNativeTxEvents(context.Context, uint64, uint64) ([]model.RawEvent, error) {
	f.calls++
	return nil, nil
}
func (f *fakeEndpoint) Close() error { return nil }

// TestClassifyRPCErrorPrunedAndPolicy 验证 EIP-4444 历史裁剪错误与 -32701 节点策略限制识别准确。
// TestClassifyRPCErrorPrunedAndPolicy verifies EIP-4444 pruned history and -32701 policy classification.
func TestClassifyRPCErrorPrunedAndPolicy(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want error
	}{
		{
			name: "eip-4444 code",
			err:  fakeRPCCodedErr{code: 4444, msg: "pruned history unavailable"},
			want: coreerrors.ErrHistoryPruned,
		},
		{
			name: "pruned text without code",
			err:  errors.New("history unavailable for requested block"),
			want: coreerrors.ErrHistoryPruned,
		},
		{
			name: "missing trie node",
			err:  errors.New("missing trie node abcdef"),
			want: coreerrors.ErrHistoryPruned,
		},
		{
			name: "rate limit remains retryable",
			err:  errors.New("rate limit exceeded"),
			want: coreerrors.ErrRetryable,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ClassifyRPCError(tc.err)
			if !errors.Is(got, tc.want) {
				t.Fatalf("ClassifyRPCError(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
	if !isNodePolicyRestricted(fakeRPCCodedErr{code: -32701, msg: "Please specify an address"}) {
		t.Fatalf("expected -32701 to be classified as node policy restricted")
	}
}

// TestFailoverClientPrunedHistoryToArchive 验证主节点返回 4444 时立即切到归档备节点且不拉黑主节点实时区块头查询。
// TestFailoverClientPrunedHistoryToArchive verifies 4444 fails over to archive node without cooling down primary for live reads.
func TestFailoverClientPrunedHistoryToArchive(t *testing.T) {
	primary := &fakeEndpoint{
		network: "ethereum-sepolia",
		logsFn: func(context.Context, ethereum.FilterQuery) ([]types.Log, error) {
			return nil, fakeRPCCodedErr{code: 4444, msg: "pruned history unavailable"}
		},
	}
	archive := &fakeEndpoint{
		network: "ethereum-sepolia",
		logsFn: func(context.Context, ethereum.FilterQuery) ([]types.Log, error) {
			return []types.Log{{BlockNumber: 12403123}}, nil
		},
	}

	var failovers int
	cli, err := NewFailoverClient([]evmEndpoint{primary, archive}, FailoverOptions{
		Cooldown: 30 * time.Second,
		OnFailover: func(fromIdx, toIdx int, _ error) {
			if fromIdx != 0 || toIdx != 1 {
				t.Fatalf("unexpected failover %d -> %d", fromIdx, toIdx)
			}
			failovers++
		},
	})
	if err != nil {
		t.Fatalf("NewFailoverClient failed: %v", err)
	}

	logs, err := cli.FilterLogs(context.Background(), ethereum.FilterQuery{})
	if err != nil {
		t.Fatalf("expected archive fallback to succeed, got: %v", err)
	}
	if len(logs) != 1 || failovers != 1 {
		t.Fatalf("unexpected logs=%d failovers=%d", len(logs), failovers)
	}

	// 4444 不应冷却主节点，后续区块头查询仍先走主节点。
	// 4444 should not cool down primary so subsequent header calls still hit primary first.
	if _, err := cli.BatchHeaders(context.Background(), 100, 100); err != nil {
		t.Fatalf("BatchHeaders failed: %v", err)
	}
	if primary.calls != 2 || archive.calls != 1 {
		t.Fatalf("expected primary=2 archive=1, got primary=%d archive=%d", primary.calls, archive.calls)
	}
}

// TestFailoverClientRateLimitCooldown 验证限流错误会触发节点冷却并在冷却期内优先使用备节点。
// TestFailoverClientRateLimitCooldown verifies retryable failures trigger endpoint cooldown and prefer healthy backups.
func TestFailoverClientRateLimitCooldown(t *testing.T) {
	now := time.Unix(1000, 0)
	primary := &fakeEndpoint{
		network: "ethereum-sepolia",
		headersFn: func(context.Context, uint64, uint64) ([]model.RawBlock, error) {
			return nil, fmt.Errorf("429 too many requests")
		},
	}
	backup := &fakeEndpoint{network: "ethereum-sepolia"}
	cli, err := NewFailoverClient([]evmEndpoint{primary, backup}, FailoverOptions{
		Cooldown: 30 * time.Second,
		Now:      func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewFailoverClient failed: %v", err)
	}

	if _, err := cli.BatchHeaders(context.Background(), 1, 1); err != nil {
		t.Fatalf("first call failed: %v", err)
	}
	// 冷却期内第二次调用应直接走 backup。
	// Second call during cooldown should bypass primary and hit backup directly.
	if _, err := cli.BatchHeaders(context.Background(), 2, 2); err != nil {
		t.Fatalf("second call failed: %v", err)
	}
	if primary.calls != 1 || backup.calls != 2 {
		t.Fatalf("expected primary=1 backup=2 during cooldown, got primary=%d backup=%d", primary.calls, backup.calls)
	}
}

// TestFailoverClientPolicyAndRangeBehavior 验证 -32701 会切换备节点，而 ErrRangeTooLarge 不切换留给上层二分。
// TestFailoverClientPolicyAndRangeBehavior verifies -32701 fails over while ErrRangeTooLarge returns directly for bisection.
func TestFailoverClientPolicyAndRangeBehavior(t *testing.T) {
	t.Run("policy -32701 fails over", func(t *testing.T) {
		p := &fakeEndpoint{
			network: "ethereum-sepolia",
			logsFn: func(context.Context, ethereum.FilterQuery) ([]types.Log, error) {
				return nil, fakeRPCCodedErr{code: -32701, msg: "Please specify an address"}
			},
		}
		b := &fakeEndpoint{
			network: "ethereum-sepolia",
			logsFn: func(context.Context, ethereum.FilterQuery) ([]types.Log, error) {
				return []types.Log{{BlockNumber: 42}}, nil
			},
		}
		cli, _ := NewFailoverClient([]evmEndpoint{p, b}, FailoverOptions{})
		logs, err := cli.FilterLogs(context.Background(), ethereum.FilterQuery{})
		if err != nil || len(logs) != 1 {
			t.Fatalf("expected backup success, got logs=%d err=%v", len(logs), err)
		}
	})

	t.Run("ErrRangeTooLarge stays on primary for bisect", func(t *testing.T) {
		p := &fakeEndpoint{
			network: "ethereum-sepolia",
			logsFn: func(context.Context, ethereum.FilterQuery) ([]types.Log, error) {
				return nil, coreerrors.ErrRangeTooLarge
			},
		}
		b := &fakeEndpoint{network: "ethereum-sepolia"}
		cli, _ := NewFailoverClient([]evmEndpoint{p, b}, FailoverOptions{})
		_, err := cli.FilterLogs(context.Background(), ethereum.FilterQuery{})
		if !errors.Is(err, coreerrors.ErrRangeTooLarge) {
			t.Fatalf("expected ErrRangeTooLarge, got %v", err)
		}
		if b.calls != 0 {
			t.Fatalf("expected backup not called on ErrRangeTooLarge, got %d", b.calls)
		}
	})

	t.Run("all failed after 4444 surfaces ErrHistoryPruned", func(t *testing.T) {
		p := &fakeEndpoint{
			network: "ethereum-sepolia",
			logsFn: func(context.Context, ethereum.FilterQuery) ([]types.Log, error) {
				return nil, fakeRPCCodedErr{code: 4444, msg: "pruned history unavailable"}
			},
		}
		b := &fakeEndpoint{
			network: "ethereum-sepolia",
			logsFn: func(context.Context, ethereum.FilterQuery) ([]types.Log, error) {
				return nil, errors.New("429 too many requests")
			},
		}
		cli, _ := NewFailoverClient([]evmEndpoint{p, b}, FailoverOptions{})
		_, err := cli.FilterLogs(context.Background(), ethereum.FilterQuery{})
		if !errors.Is(err, coreerrors.ErrHistoryPruned) {
			t.Fatalf("expected ErrHistoryPruned when backup fails after 4444, got %v", err)
		}
	})
}
