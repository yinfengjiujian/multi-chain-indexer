package app

import (
	"context"
	"errors"
	"testing"

	"github.com/yinfengjiujian/multi-chain-indexer/internal/config"
	coreerrors "github.com/yinfengjiujian/multi-chain-indexer/internal/core/errors"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
)

// stubIdentityAdapter 模拟返回预设 chain_id 和创世哈希的链适配器。
// stubIdentityAdapter returns fixed chain ID and genesis hash values for identity check tests.
type stubIdentityAdapter struct {
	chainID     string
	genesisHash string
}

// ChainType 返回固定链家族 evm。
// ChainType returns evm.
func (s *stubIdentityAdapter) ChainType() model.ChainType { return model.ChainTypeEVM }

// Network 返回测试网络名称。
// Network returns the stub network name.
func (s *stubIdentityAdapter) Network() string { return "ethereum-sepolia" }

// NetworkIdentity 返回预设网络身份。
// NetworkIdentity returns the configured stub network identity.
func (s *stubIdentityAdapter) NetworkIdentity(context.Context) (model.NetworkIdentity, error) {
	return model.NetworkIdentity{
		ChainType:     model.ChainTypeEVM,
		Network:       "ethereum-sepolia",
		NativeChainID: s.chainID,
		GenesisHash:   s.genesisHash,
	}, nil
}

// LatestHeight 返回测试高度 0。
// LatestHeight returns stub height 0.
func (s *stubIdentityAdapter) LatestHeight(context.Context) (uint64, error) { return 0, nil }

// Close 为空操作。
// Close is a no-op.
func (s *stubIdentityAdapter) Close() error { return nil }

// TestParseMode 验证 --mode 枚举解析与非法参数报错。
// TestParseMode verifies mode parsing and ErrFatalConfig on invalid inputs.
func TestParseMode(t *testing.T) {
	for _, raw := range []string{"all", "INDEXER", " api "} {
		if _, err := ParseMode(raw); err != nil {
			t.Fatalf("expected valid mode for %q, got %v", raw, err)
		}
	}
	if _, err := ParseMode("worker"); !errors.Is(err, coreerrors.ErrFatalConfig) {
		t.Fatalf("expected ErrFatalConfig for invalid mode, got %v", err)
	}
}

// TestVerifyNetworkIdentity 验证 chain_id 与创世哈希防混库强校验逻辑。
// TestVerifyNetworkIdentity verifies chain ID and genesis hash mismatch protection.
func TestVerifyNetworkIdentity(t *testing.T) {
	ctx := context.Background()
	adapter := &stubIdentityAdapter{chainID: "11155111", genesisHash: "0xabc"}

	if _, err := VerifyNetworkIdentity(ctx, adapter, "11155111", "0xABC"); err != nil {
		t.Fatalf("expected identity match, got %v", err)
	}
	if _, err := VerifyNetworkIdentity(ctx, adapter, "1", ""); !errors.Is(err, coreerrors.ErrNetworkMismatch) {
		t.Fatalf("expected ErrNetworkMismatch on chain_id, got %v", err)
	}
	if _, err := VerifyNetworkIdentity(ctx, adapter, "11155111", "0xdef"); !errors.Is(err, coreerrors.ErrNetworkMismatch) {
		t.Fatalf("expected ErrNetworkMismatch on genesis_hash, got %v", err)
	}
}

// TestBuildRegistriesAndTasks 验证默认注册表初始化及按配置装配启用任务。
// TestBuildRegistriesAndTasks verifies default registries and task binding resolution from ChainConfig.
func TestBuildRegistriesAndTasks(t *testing.T) {
	regs, err := BuildDefaultRegistries()
	if err != nil {
		t.Fatalf("BuildDefaultRegistries failed: %v", err)
	}
	bindings, err := BuildTaskBindings(config.ChainConfig{
		Key:     "ethereum-sepolia",
		Adapter: model.ChainTypeEVM,
		Tasks: []config.TaskConfig{
			{TaskKey: "all", Decoder: "erc20_transfer", DecoderVersion: "v1", Scope: "full", Enabled: true},
			{TaskKey: "nft_all", Decoder: "erc721_transfer", DecoderVersion: "v1", Scope: "full", Enabled: true},
			{TaskKey: "disabled_task", Decoder: "erc20_transfer", DecoderVersion: "v1", Scope: "contract", Enabled: false},
			{TaskKey: "usdc", Decoder: "erc20_transfer", DecoderVersion: "v1", Scope: "contract", ScopeParams: map[string]any{"contracts": []string{"0xUSDC"}}, Enabled: true},
		},
	}, regs)
	if err != nil {
		t.Fatalf("BuildTaskBindings failed: %v", err)
	}
	if len(bindings) != 3 || bindings[0].TaskKey != "all" || bindings[1].TaskKey != "nft_all" || bindings[2].TaskKey != "usdc" {
		t.Fatalf("unexpected bindings: %+v", bindings)
	}
}
