package scope

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/engine/registry"
)

// TestFullScope 验证全量 Scope 对非空与空事件的匹配行为。
// TestFullScope verifies FullScope matching for non-nil and nil events.
func TestFullScope(t *testing.T) {
	ctx := context.Background()
	s := NewFullScope()

	if s.Name() != NameFull {
		t.Fatalf("expected name %q, got %q", NameFull, s.Name())
	}
	if ok, err := s.Match(ctx, &model.RawEvent{}); err != nil || !ok {
		t.Fatalf("expected true, nil for non-nil event, got ok=%v err=%v", ok, err)
	}
	if ok, err := s.Match(ctx, nil); err != nil || ok {
		t.Fatalf("expected false, nil for nil event, got ok=%v err=%v", ok, err)
	}
}

// TestContractScope 验证合约白名单归一化、Base58 大小写敏感、空列表与 Params 防篡改副本。
// TestContractScope verifies contract normalization, Base58 case sensitivity, empty lists, and defensive Params cloning.
func TestContractScope(t *testing.T) {
	ctx := context.Background()
	evmAddr := "0xAbCdEf0000000000000000000000000000000001"
	tronAddr := "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t"
	s := NewContractScope([]string{evmAddr, "0xabcdef0000000000000000000000000000000001", tronAddr})

	cases := []struct {
		name     string
		contract string
		want     bool
	}{
		{name: "evm lowercase hit", contract: "0xabcdef0000000000000000000000000000000001", want: true},
		{name: "evm mixed case hit", contract: "0xABCDEF0000000000000000000000000000000001", want: true},
		{name: "tron exact case hit", contract: tronAddr, want: true},
		{name: "tron wrong case miss", contract: "tr7nhqjekqxgtci8q8zy4pl8otszgjlj6t", want: false},
		{name: "unlisted miss", contract: "0x9999", want: false},
		{name: "empty miss", contract: "", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := s.Match(ctx, &model.RawEvent{ContractAddr: tc.contract})
			if err != nil || got != tc.want {
				t.Fatalf("contract=%q want=%v got=%v err=%v", tc.contract, tc.want, got, err)
			}
		})
	}

	// 验证外部修改 Params 返回切片不会污染内部状态。
	// Verify mutating the returned Params slice does not corrupt internal state.
	contracts := s.Params()["contracts"].([]string)
	if len(contracts) != 2 {
		t.Fatalf("expected 2 deduplicated contracts, got %v", contracts)
	}
	contracts[0] = "mutated"
	if got := s.Params()["contracts"].([]string)[0]; got == "mutated" {
		t.Fatal("Params slice was not defensively cloned")
	}

	// 空列表匹配任何事件均为 false。
	// Empty contract list matches nothing.
	empty := NewContractScope(nil)
	if ok, err := empty.Match(ctx, &model.RawEvent{ContractAddr: evmAddr}); err != nil || ok {
		t.Fatalf("expected empty scope miss, got ok=%v err=%v", ok, err)
	}
}

// TestAddressScopeAndConcurrency 验证监听地址热更新、Params 不下推提示与并发读写安全。
// TestAddressScopeAndConcurrency verifies hot updates, pushDown=false Params, and concurrent read/write safety.
func TestAddressScopeAndConcurrency(t *testing.T) {
	ctx := context.Background()
	s := NewAddressScope([]string{"0xAlice"})

	if pushDown, ok := s.Params()["pushDown"].(bool); !ok || pushDown {
		t.Fatalf("expected pushDown=false, got %+v", s.Params())
	}

	ev := &model.RawEvent{Participants: []string{"0xbob", "0xalice"}}
	if ok, err := s.Match(ctx, ev); err != nil || !ok {
		t.Fatalf("expected hit for 0xalice, got ok=%v err=%v", ok, err)
	}

	s.Remove("0xALICE")
	if ok, err := s.Match(ctx, ev); err != nil || ok {
		t.Fatalf("expected miss after remove, got ok=%v err=%v", ok, err)
	}

	s.Add("0xBoB")
	if ok, err := s.Match(ctx, ev); err != nil || !ok {
		t.Fatalf("expected hit after incremental Add, got ok=%v err=%v", ok, err)
	}

	s.Replace([]string{"0xcarol"})
	if s.Count() != 1 {
		t.Fatalf("expected count=1 after Replace, got %d", s.Count())
	}

	// 并发增删改查，配合 go test -race 检测数据竞争。
	// Concurrent reads and writes verified under go test -race.
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(2)
		addr := fmt.Sprintf("0xaddr%d", i)
		go func() {
			defer wg.Done()
			for range 50 {
				s.Add(addr)
				s.Remove(addr)
			}
		}()
		go func() {
			defer wg.Done()
			for range 50 {
				_, _ = s.Match(ctx, &model.RawEvent{Participants: []string{addr, "0xcarol"}})
				_ = s.Count()
			}
		}()
	}
	wg.Wait()
}

// TestCompositeScopeViaRegistry 验证通过 ScopeRegistry 装配 AND/OR 嵌套组合 Scope 及异常场景。
// TestCompositeScopeViaRegistry verifies building nested AND/OR composite scopes via ScopeRegistry and error handling.
func TestCompositeScopeViaRegistry(t *testing.T) {
	ctx := context.Background()
	reg := registry.NewScopeRegistry()
	if err := RegisterBuiltins(reg); err != nil {
		t.Fatalf("RegisterBuiltins failed: %v", err)
	}

	rawAND := json.RawMessage(`{
		"op": "and",
		"scopes": [
			{"name": "contract", "params": {"contracts": ["0xToken"]}},
			{"name": "address", "params": {"addresses": ["0xAlice"]}}
		]
	}`)
	andScope, err := reg.Build(NameComposite, rawAND)
	if err != nil {
		t.Fatalf("build AND scope failed: %v", err)
	}

	hit := &model.RawEvent{ContractAddr: "0xtoken", Participants: []string{"0xalice"}}
	missAddr := &model.RawEvent{ContractAddr: "0xtoken", Participants: []string{"0xbob"}}
	if ok, err := andScope.Match(ctx, hit); err != nil || !ok {
		t.Fatalf("expected AND hit, got ok=%v err=%v", ok, err)
	}
	if ok, err := andScope.Match(ctx, missAddr); err != nil || ok {
		t.Fatalf("expected AND miss, got ok=%v err=%v", ok, err)
	}

	rawOR := json.RawMessage(`{
		"op": "OR",
		"scopes": [
			{"name": "contract", "params": {"contracts": ["0xToken"]}},
			{"name": "address", "params": {"addresses": ["0xBob"]}}
		]
	}`)
	orScope, err := reg.Build(NameComposite, rawOR)
	if err != nil {
		t.Fatalf("build OR scope failed: %v", err)
	}
	if ok, err := orScope.Match(ctx, missAddr); err != nil || !ok {
		t.Fatalf("expected OR hit on address, got ok=%v err=%v", ok, err)
	}

	// 验证取消上下文时立即中止匹配。
	// Verify canceled context aborts matching immediately.
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := andScope.Match(canceledCtx, hit); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	// 验证非法运算符和空子列表均报错。
	// Verify invalid operator and empty children fail fast.
	if _, err := NewCompositeScope("xor", NewFullScope()); err == nil {
		t.Fatal("expected error for invalid op")
	}
	if _, err := NewCompositeScope(OpAND); err == nil {
		t.Fatal("expected error for empty children")
	}
	if err := RegisterBuiltins(nil); err == nil {
		t.Fatal("expected error for nil registry")
	}
}
