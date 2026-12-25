package scope

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/ports"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/engine/registry"
)

const (
	// NameFull 是全量扫描 Scope 的注册名称。
	// NameFull is the registry name for the full-scan scope.
	NameFull = "full"
	// NameContract 是合约过滤 Scope 的注册名称。
	// NameContract is the registry name for the contract-filter scope.
	NameContract = "contract"
	// NameAddress 是地址监听 Scope 的注册名称。
	// NameAddress is the registry name for the watched-address scope.
	NameAddress = "address"
	// NameComposite 是组合（AND/OR）Scope 的注册名称。
	// NameComposite is the registry name for the composite (AND/OR) scope.
	NameComposite = "composite"
)

// 编译期断言，确保四个内置 Scope 均完整实现 ports.Scope 接口。
// Compile-time checks ensuring all four built-in scopes satisfy ports.Scope.
var (
	_ ports.Scope = (*FullScope)(nil)
	_ ports.Scope = (*ContractScope)(nil)
	_ ports.Scope = (*AddressScope)(nil)
	_ ports.Scope = (*CompositeScope)(nil)
)

// RegisterBuiltins 将内置的 full、contract、address 与 composite 工厂注册到指定 ScopeRegistry。
// RegisterBuiltins registers the built-in full, contract, address, and composite factories into the given ScopeRegistry.
func RegisterBuiltins(reg *registry.ScopeRegistry) error {
	if reg == nil {
		return fmt.Errorf("scope registry must not be nil")
	}
	entries := []struct {
		name    string
		factory registry.ScopeFactory
	}{
		{name: NameFull, factory: newFullFromJSON},
		{name: NameContract, factory: newContractFromJSON},
		{name: NameAddress, factory: newAddressFromJSON},
		{name: NameComposite, factory: func(params json.RawMessage) (ports.Scope, error) {
			return newCompositeFromJSON(reg, params)
		}},
	}
	for _, e := range entries {
		if err := reg.Register(e.name, e.factory); err != nil {
			return err
		}
	}
	return nil
}

// normalizeAddr 对 0x Hex 地址（EVM）做小写归一化，同时保留 Base58 地址（TRON/Solana）的大小写敏感性。
// normalizeAddr lowercases 0x hex addresses (EVM) while preserving case sensitivity for Base58 addresses (TRON/Solana).
func normalizeAddr(raw string) string {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, "0x") || strings.HasPrefix(s, "0X") {
		return strings.ToLower(s)
	}
	return s
}

// FullScope 匹配所有非空原始事件，供全量索引任务使用。
// FullScope matches every non-nil raw event for full-chain indexing tasks.
type FullScope struct{}

// NewFullScope 创建一个全量匹配 Scope。
// NewFullScope creates a full-scan scope.
func NewFullScope() *FullScope { return &FullScope{} }

// newFullFromJSON 从 JSON 参数构造 FullScope。
// newFullFromJSON constructs a FullScope from raw JSON parameters.
func newFullFromJSON(json.RawMessage) (ports.Scope, error) {
	return NewFullScope(), nil
}

// Name 返回 Scope 名称 "full"。
// Name returns the scope name "full".
func (s *FullScope) Name() string { return NameFull }

// Params 向 QueryPlanner 提供全量扫描提示。
// Params returns a full-scan hint for QueryPlanner.
func (s *FullScope) Params() map[string]any {
	return map[string]any{"fullScan": true}
}

// Match 对任意非空事件返回 true。
// Match returns true for any non-nil raw event.
func (s *FullScope) Match(_ context.Context, event *model.RawEvent) (bool, error) {
	return event != nil, nil
}

// contractParams 定义 ContractScope 的 JSON 配置参数结构。
// contractParams defines the JSON parameter schema for ContractScope.
type contractParams struct {
	Contracts []string `json:"contracts"`
}

// ContractScope 仅匹配位于指定合约白名单内的原始事件（O(1) 哈希查找）。
// ContractScope matches raw events emitted by an allowlisted set of contracts using O(1) lookup.
type ContractScope struct {
	// 归一化后的合约地址哈希集合（O(1) 匹配）。
	// Normalized contract address set for O(1) lookup.
	set map[string]struct{}
	// 排序后的合约地址切片（供 QueryPlanner 下推 RPC）。
	// Sorted contract list passed to QueryPlanner.
	list []string
}

// NewContractScope 创建合约过滤 Scope，并对地址做去重归一化与排序。
// NewContractScope creates a contract-filter scope with normalized, deduplicated, sorted addresses.
func NewContractScope(contracts []string) *ContractScope {
	set := make(map[string]struct{}, len(contracts))
	for _, raw := range contracts {
		if norm := normalizeAddr(raw); norm != "" {
			set[norm] = struct{}{}
		}
	}
	list := make([]string, 0, len(set))
	for addr := range set {
		list = append(list, addr)
	}
	sort.Strings(list)
	return &ContractScope{set: set, list: list}
}

// newContractFromJSON 解析 JSON 参数并创建 ContractScope。
// newContractFromJSON parses JSON parameters and constructs a ContractScope.
func newContractFromJSON(raw json.RawMessage) (ports.Scope, error) {
	var p contractParams
	if len(bytesTrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, fmt.Errorf("invalid contract scope params: %w", err)
		}
	}
	return NewContractScope(p.Contracts), nil
}

// Name 返回 Scope 名称 "contract"。
// Name returns the scope name "contract".
func (s *ContractScope) Name() string { return NameContract }

// Params 返回可下推给 QueryPlanner 的合约地址副本切片。
// Params returns a cloned slice of contract addresses for QueryPlanner push-down.
func (s *ContractScope) Params() map[string]any {
	cp := make([]string, len(s.list))
	copy(cp, s.list)
	return map[string]any{"contracts": cp}
}

// Match 判断事件的合约地址是否命中白名单。
// Match reports whether the event contract address is in the allowlist.
func (s *ContractScope) Match(_ context.Context, event *model.RawEvent) (bool, error) {
	if event == nil || event.ContractAddr == "" {
		return false, nil
	}
	_, ok := s.set[normalizeAddr(event.ContractAddr)]
	return ok, nil
}

// addressParams 定义 AddressScope 的 JSON 配置参数结构。
// addressParams defines the JSON parameter schema for AddressScope.
type addressParams struct {
	Addresses []string `json:"addresses"`
}

// AddressScope 维护并发安全的内存监听地址集合，供热加载与 O(1) 事件参与方匹配。
// AddressScope maintains a concurrency-safe in-memory set of watched addresses for hot reload and O(1) matching.
type AddressScope struct {
	// 读写锁，保护 addrs 支持后台热加载与主采集并发读取。
	// Read-write mutex allowing concurrent matching and hot reload.
	mu sync.RWMutex
	// 归一化后的监听地址集合。
	// Set of normalized watched addresses.
	addrs map[string]struct{}
}

// NewAddressScope 创建一个初始化好监听地址的 AddressScope。
// NewAddressScope creates an AddressScope initialized with the given addresses.
func NewAddressScope(addresses []string) *AddressScope {
	s := &AddressScope{addrs: make(map[string]struct{}, len(addresses))}
	s.Add(addresses...)
	return s
}

// newAddressFromJSON 解析 JSON 参数并创建 AddressScope。
// newAddressFromJSON parses JSON parameters and constructs an AddressScope.
func newAddressFromJSON(raw json.RawMessage) (ports.Scope, error) {
	var p addressParams
	if len(bytesTrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, fmt.Errorf("invalid address scope params: %w", err)
		}
	}
	return NewAddressScope(p.Addresses), nil
}

// Add 增量添加监听地址（并发安全，适合按 watched_address.id 热加载）。
// Add incrementally adds watched addresses in a concurrency-safe manner for hot reloading.
func (s *AddressScope) Add(addresses ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, raw := range addresses {
		if norm := normalizeAddr(raw); norm != "" {
			s.addrs[norm] = struct{}{}
		}
	}
}

// Remove 移除指定监听地址（并发安全）。
// Remove deletes the given watched addresses in a concurrency-safe manner.
func (s *AddressScope) Remove(addresses ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, raw := range addresses {
		delete(s.addrs, normalizeAddr(raw))
	}
}

// Replace 原子替换完整监听地址集合（并发安全）。
// Replace atomically replaces the entire watched address set in a concurrency-safe manner.
func (s *AddressScope) Replace(addresses []string) {
	next := make(map[string]struct{}, len(addresses))
	for _, raw := range addresses {
		if norm := normalizeAddr(raw); norm != "" {
			next[norm] = struct{}{}
		}
	}
	s.mu.Lock()
	s.addrs = next
	s.mu.Unlock()
}

// Count 返回当前内存监听地址数量。
// Count returns the current number of watched addresses in memory.
func (s *AddressScope) Count() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.addrs)
}

// Name 返回 Scope 名称 "address"。
// Name returns the scope name "address".
func (s *AddressScope) Name() string { return NameAddress }

// Params 返回不下推大量地址到 RPC 的元信息，避免触发节点参数或结果集上限。
// Params returns metadata signaling not to push large address lists down to RPC queries.
func (s *AddressScope) Params() map[string]any {
	return map[string]any{
		"pushDown":     false,
		"addressCount": s.Count(),
	}
}

// Match 判断事件的 Participants 中是否有任一地址命中监听集合。
// Match reports whether any participant address in the event matches the watched set.
func (s *AddressScope) Match(_ context.Context, event *model.RawEvent) (bool, error) {
	if event == nil || len(event.Participants) == 0 {
		return false, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, raw := range event.Participants {
		if _, ok := s.addrs[normalizeAddr(raw)]; ok {
			return true, nil
		}
	}
	return false, nil
}

// LogicalOp 定义组合 Scope 的布尔运算类型。
// LogicalOp defines the boolean operator used by CompositeScope.
type LogicalOp string

const (
	// OpAND 表示所有子 Scope 都必须命中。
	// OpAND requires every child scope to match.
	OpAND LogicalOp = "and"
	// OpOR 表示任意一个子 Scope 命中即可。
	// OpOR succeeds when any child scope matches.
	OpOR LogicalOp = "or"
)

// compositeParams 定义 CompositeScope 的 JSON 配置参数结构。
// compositeParams defines the JSON parameter schema for CompositeScope.
type compositeParams struct {
	Op     string           `json:"op"`
	Scopes []compositeChild `json:"scopes"`
}

// compositeChild 描述 CompositeScope 中的单个子 Scope 声明。
// compositeChild describes a single child scope entry inside CompositeScope.
type compositeChild struct {
	Name   string          `json:"name"`
	Params json.RawMessage `json:"params"`
}

// CompositeScope 使用 AND 或 OR 组合多个子 Scope，支持嵌套复杂业务过滤逻辑。
// CompositeScope combines multiple child scopes with AND or OR semantics for nested business filters.
type CompositeScope struct {
	// 组合布尔运算符（and 或 or）。
	// Boolean operator (and / or).
	op LogicalOp
	// 子 Scope 列表（支持递归嵌套）。
	// Child scopes evaluated with short-circuiting.
	children []ports.Scope
}

// NewCompositeScope 校验运算符与子 Scope 列表后创建 CompositeScope。
// NewCompositeScope validates the operator and child scopes and constructs a CompositeScope.
func NewCompositeScope(op LogicalOp, children ...ports.Scope) (*CompositeScope, error) {
	normOp := LogicalOp(strings.ToLower(strings.TrimSpace(string(op))))
	if normOp != OpAND && normOp != OpOR {
		return nil, fmt.Errorf("invalid composite op %q (must be \"and\" or \"or\")", op)
	}
	if len(children) == 0 {
		return nil, fmt.Errorf("composite scope requires at least one child scope")
	}
	copied := make([]ports.Scope, len(children))
	for i, child := range children {
		if child == nil {
			return nil, fmt.Errorf("composite child scope at index %d must not be nil", i)
		}
		copied[i] = child
	}
	return &CompositeScope{op: normOp, children: copied}, nil
}

// newCompositeFromJSON 借助 ScopeRegistry 递归构建所有子 Scope 并组装 CompositeScope。
// newCompositeFromJSON recursively builds child scopes via ScopeRegistry and assembles a CompositeScope.
func newCompositeFromJSON(reg *registry.ScopeRegistry, raw json.RawMessage) (ports.Scope, error) {
	var p compositeParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, fmt.Errorf("invalid composite scope params: %w", err)
	}
	children := make([]ports.Scope, 0, len(p.Scopes))
	for i, child := range p.Scopes {
		sc, err := reg.Build(child.Name, child.Params)
		if err != nil {
			return nil, fmt.Errorf("build composite child[%d] %q: %w", i, child.Name, err)
		}
		children = append(children, sc)
	}
	return NewCompositeScope(LogicalOp(p.Op), children...)
}

// Name 返回 Scope 名称 "composite"。
// Name returns the scope name "composite".
func (s *CompositeScope) Name() string { return NameComposite }

// Params 返回运算符与所有子 Scope 的参数快照。
// Params returns the operator and a snapshot of child scope parameters.
func (s *CompositeScope) Params() map[string]any {
	children := make([]map[string]any, 0, len(s.children))
	for _, c := range s.children {
		children = append(children, map[string]any{
			"name":   c.Name(),
			"params": c.Params(),
		})
	}
	return map[string]any{
		"op":     string(s.op),
		"scopes": children,
	}
}

// Match 按 AND/OR 短路求值匹配子 Scope；若上下文已取消则返回 ctx.Err()。
// Match evaluates child scopes with AND/OR short-circuiting, aborting early if ctx is canceled.
func (s *CompositeScope) Match(ctx context.Context, event *model.RawEvent) (bool, error) {
	for _, c := range s.children {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		ok, err := c.Match(ctx, event)
		if err != nil {
			return false, err
		}
		if s.op == OpAND && !ok {
			return false, nil
		}
		if s.op == OpOR && ok {
			return true, nil
		}
	}
	// AND 全命中返回 true；OR 全未命中返回 false。
	// For AND all children matched (true); for OR none matched (false).
	return s.op == OpAND, nil
}

// bytesTrimSpace 去除 JSON 字节切片首尾空白。
// bytesTrimSpace trims leading and trailing ASCII whitespace from raw JSON bytes.
func bytesTrimSpace(b []byte) []byte {
	return []byte(strings.TrimSpace(string(b)))
}

// ExtractAddressScopes 递归提取 Scope（含 CompositeScope 子节点）中的全部 AddressScope 实例，供热加载器挂载。
// ExtractAddressScopes recursively collects all AddressScope instances (including nested composite children) for hot reload.
func ExtractAddressScopes(s ports.Scope) []*AddressScope {
	switch v := s.(type) {
	case *AddressScope:
		return []*AddressScope{v}
	case *CompositeScope:
		var out []*AddressScope
		for _, child := range v.children {
			out = append(out, ExtractAddressScopes(child)...)
		}
		return out
	default:
		return nil
	}
}
