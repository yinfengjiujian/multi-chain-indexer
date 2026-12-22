package finality

import (
	"context"
	"errors"
	"testing"

	coreerrors "github.com/yinfengjiujian/multi-chain-indexer/internal/core/errors"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
)

// stubAdapter 模拟支持 FinalizedHeightProvider 的 EVM 适配器。
// stubAdapter simulates an EVM adapter implementing FinalizedHeightProvider.
type stubAdapter struct {
	latest    uint64
	finalized uint64
}

// ChainType 返回固定链家族 evm。
// ChainType returns evm.
func (s *stubAdapter) ChainType() model.ChainType { return model.ChainTypeEVM }

// Network 返回测试网络名称。
// Network returns the stub network name.
func (s *stubAdapter) Network() string { return "ethereum-sepolia" }

// NetworkIdentity 返回空测试身份。
// NetworkIdentity returns a stub network identity.
func (s *stubAdapter) NetworkIdentity(context.Context) (model.NetworkIdentity, error) {
	return model.NetworkIdentity{ChainType: model.ChainTypeEVM, Network: "ethereum-sepolia"}, nil
}

// LatestHeight 返回预设最新高度。
// LatestHeight returns the configured latest height.
func (s *stubAdapter) LatestHeight(context.Context) (uint64, error) { return s.latest, nil }

// FinalizedHeight 返回预设 finalized 高度。
// FinalizedHeight returns the configured finalized height.
func (s *stubAdapter) FinalizedHeight(context.Context) (uint64, error) { return s.finalized, nil }

// Close 为空操作。
// Close is a no-op.
func (s *stubAdapter) Close() error { return nil }

// TestEVMFinalityPolicy 验证确认缓冲、finalized 标签切换、连续性检查与 Reorg 深度熔断。
// TestEVMFinalityPolicy verifies confirmation lag, finalized tag switching, continuity check, and reorg depth guard.
func TestEVMFinalityPolicy(t *testing.T) {
	ctx := context.Background()
	adapter := &stubAdapter{latest: 100, finalized: 80}

	lagPolicy := NewEVMFinalityPolicy(PolicyOptions{Confirmations: 6, MaxReorgDepth: 3})
	safe, err := lagPolicy.SafeHead(ctx, adapter)
	if err != nil || safe != 94 {
		t.Fatalf("expected safeHead=94, got %d err=%v", safe, err)
	}

	finPolicy := NewEVMFinalityPolicy(PolicyOptions{UseFinalizedHead: true, MaxReorgDepth: 3})
	safe, err = finPolicy.SafeHead(ctx, adapter)
	if err != nil || safe != 80 {
		t.Fatalf("expected finalized safeHead=80, got %d err=%v", safe, err)
	}

	prev := &model.RawBlock{Height: 10, Hash: "0xAbC"}
	goodNext := &model.RawBlock{Height: 11, ParentHash: "0xabc"}
	badNext := &model.RawBlock{Height: 11, ParentHash: "0xdef"}
	if !lagPolicy.VerifyContinuity(prev, goodNext) {
		t.Fatal("expected continuity true")
	}
	if lagPolicy.VerifyContinuity(prev, badNext) {
		t.Fatal("expected continuity false on hash mismatch")
	}

	// 回滚 3 块（10, 9, 8）在阈值内，回滚 4 块触发 ErrReorgTooDeep。
	// Rolling back 3 blocks is allowed; rolling back 4 triggers ErrReorgTooDeep.
	if err := lagPolicy.CheckReorgDepth(10, 8); err != nil {
		t.Fatalf("expected depth=3 allowed, got %v", err)
	}
	if err := lagPolicy.CheckReorgDepth(10, 7); !errors.Is(err, coreerrors.ErrReorgTooDeep) {
		t.Fatalf("expected ErrReorgTooDeep for depth=4, got %v", err)
	}
}
