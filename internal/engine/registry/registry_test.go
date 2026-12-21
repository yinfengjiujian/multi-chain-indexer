package registry

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/ports"
)

// stubAdapter 是注册表单元测试使用的最小 ChainAdapter 桩实现。
// stubAdapter is a minimal ChainAdapter stub used by registry unit tests.
type stubAdapter struct{ network string }

// ChainType 返回固定链家族 evm。
// ChainType returns the fixed chain type evm.
func (s *stubAdapter) ChainType() model.ChainType { return model.ChainTypeEVM }

// Network 返回测试网络标识。
// Network returns the stub network identifier.
func (s *stubAdapter) Network() string { return s.network }

// NetworkIdentity 返回空网络身份。
// NetworkIdentity returns a stub network identity.
func (s *stubAdapter) NetworkIdentity(context.Context) (model.NetworkIdentity, error) {
	return model.NetworkIdentity{ChainType: model.ChainTypeEVM, Network: s.network}, nil
}

// LatestHeight 返回测试高度 1。
// LatestHeight returns stub height 1.
func (s *stubAdapter) LatestHeight(context.Context) (uint64, error) { return 1, nil }

// Close 为空操作。
// Close is a no-op.
func (s *stubAdapter) Close() error { return nil }

// stubScope 是注册表单元测试使用的最小 Scope 桩实现。
// stubScope is a minimal Scope stub used by registry unit tests.
type stubScope struct{ name string }

// Name 返回测试 Scope 名称。
// Name returns the stub scope name.
func (s *stubScope) Name() string { return s.name }

// Params 返回空参数表。
// Params returns an empty parameter map.
func (s *stubScope) Params() map[string]any { return nil }

// Match 恒返回 true。
// Match always returns true.
func (s *stubScope) Match(context.Context, *model.RawEvent) (bool, error) { return true, nil }

// stubDecoder 是注册表单元测试使用的最小 Decoder 桩实现。
// stubDecoder is a minimal Decoder stub used by registry unit tests.
type stubDecoder struct {
	chain   model.ChainType
	name    string
	version string
}

// Name 返回测试 Decoder 名称。
// Name returns the stub decoder name.
func (d *stubDecoder) Name() string { return d.name }

// Version 返回测试 Decoder 版本。
// Version returns the stub decoder version.
func (d *stubDecoder) Version() string { return d.version }

// ChainType 返回测试 Decoder 所属链家族。
// ChainType returns the stub decoder chain type.
func (d *stubDecoder) ChainType() model.ChainType { return d.chain }

// SupportedTypes 返回空事件类型列表。
// SupportedTypes returns nil supported types.
func (d *stubDecoder) SupportedTypes() []string { return nil }

// Decode 返回空记录切片。
// Decode returns nil records.
func (d *stubDecoder) Decode(context.Context, *model.RawEvent) ([]model.DecodedRecord, error) {
	return nil, nil
}

// TestChainRegistry 验证链工厂注册、构建、重复注册与未注册报错行为。
// TestChainRegistry verifies chain factory registration, building, duplicate rejection, and missing lookup errors.
func TestChainRegistry(t *testing.T) {
	reg := NewChainRegistry()
	factory := func(json.RawMessage) (ports.ChainAdapter, error) {
		return &stubAdapter{network: "ethereum-sepolia"}, nil
	}

	if err := reg.Register(model.ChainTypeEVM, factory); err != nil {
		t.Fatalf("unexpected register error: %v", err)
	}
	if err := reg.Register(model.ChainTypeEVM, factory); err == nil {
		t.Fatal("expected duplicate registration error")
	}

	adapter, err := reg.Build(model.ChainTypeEVM, nil)
	if err != nil || adapter.Network() != "ethereum-sepolia" {
		t.Fatalf("unexpected build result: adapter=%v err=%v", adapter, err)
	}
	if _, err := reg.Build(model.ChainTypeTRON, nil); err == nil {
		t.Fatal("expected error for unregistered chain type")
	}
}

// TestScopeRegistry 验证 Scope 工厂注册、构建与错误处理。
// TestScopeRegistry verifies scope factory registration, building, and error handling.
func TestScopeRegistry(t *testing.T) {
	reg := NewScopeRegistry()
	factory := func(json.RawMessage) (ports.Scope, error) {
		return &stubScope{name: "full"}, nil
	}

	if err := reg.Register("full", factory); err != nil {
		t.Fatalf("unexpected register error: %v", err)
	}
	if err := reg.Register("full", factory); err == nil {
		t.Fatal("expected duplicate registration error")
	}
	s, err := reg.Build("full", nil)
	if err != nil || s.Name() != "full" {
		t.Fatalf("unexpected build result: scope=%v err=%v", s, err)
	}
	if _, err := reg.Build("missing", nil); err == nil {
		t.Fatal("expected error for unregistered scope")
	}
}

// TestDecoderRegistry 验证带版本 Decoder 注册、查询、列举与重复拒绝。
// TestDecoderRegistry verifies versioned decoder registration, lookup, listing, and duplicate rejection.
func TestDecoderRegistry(t *testing.T) {
	reg := NewDecoderRegistry()
	d1 := &stubDecoder{chain: model.ChainTypeEVM, name: "erc20_transfer", version: "v1"}
	d2 := &stubDecoder{chain: model.ChainTypeEVM, name: "erc721_transfer", version: "v1"}

	if err := reg.Register(d1); err != nil {
		t.Fatalf("register d1: %v", err)
	}
	if err := reg.Register(d2); err != nil {
		t.Fatalf("register d2: %v", err)
	}
	if err := reg.Register(d1); err == nil {
		t.Fatal("expected duplicate decoder registration error")
	}

	got, err := reg.Get(model.ChainTypeEVM, "erc20_transfer", "v1")
	if err != nil || got.Name() != "erc20_transfer" {
		t.Fatalf("unexpected get result: got=%v err=%v", got, err)
	}
	if _, err := reg.Get(model.ChainTypeEVM, "erc20_transfer", "v2"); err == nil {
		t.Fatal("expected error for unregistered decoder version")
	}

	keys := reg.ListKeys()
	if len(keys) != 2 || keys[0] != "evm/erc20_transfer@v1" || keys[1] != "evm/erc721_transfer@v1" {
		t.Fatalf("unexpected decoder keys: %v", keys)
	}
}
