package registry

import (
	"encoding/json"
	"fmt"
	"sort"
	"sync"

	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/ports"
)

// ChainFactory 定义根据网络配置 JSON 创建 ChainAdapter 实例的工厂函数签名。
// ChainFactory constructs a ChainAdapter instance from raw JSON network configuration.
type ChainFactory func(rawCfg json.RawMessage) (ports.ChainAdapter, error)

// ChainRegistry 维护 chain_type 到 ChainFactory 的编译期静态注册表。
// ChainRegistry maintains a compile-time static registry mapping chain types to ChainFactory functions.
type ChainRegistry struct {
	// 读写锁，保证并发注册与查找工厂线程安全。
	// Read-write mutex protecting the factory map.
	mu sync.RWMutex
	// 链家族类型到适配器工厂函数的映射表。
	// Map of chain type to adapter factory function.
	factories map[model.ChainType]ChainFactory
}

// NewChainRegistry 创建一个空的 ChainRegistry。
// NewChainRegistry creates an empty ChainRegistry.
func NewChainRegistry() *ChainRegistry {
	return &ChainRegistry{factories: make(map[model.ChainType]ChainFactory)}
}

// Register 注册指定链家族的适配器工厂；重复注册或参数为空时返回错误。
// Register registers an adapter factory for a chain type, returning an error on duplicates or nil factory.
func (r *ChainRegistry) Register(chainType model.ChainType, factory ChainFactory) error {
	if chainType == "" {
		return fmt.Errorf("chain type must not be empty")
	}
	if factory == nil {
		return fmt.Errorf("chain factory for %q must not be nil", chainType)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.factories[chainType]; exists {
		return fmt.Errorf("chain adapter %q already registered", chainType)
	}
	r.factories[chainType] = factory
	return nil
}

// Build 根据链家族名称和原始 JSON 配置构建 ChainAdapter 实例。
// Build constructs a ChainAdapter instance for the given chain type and raw JSON config.
func (r *ChainRegistry) Build(chainType model.ChainType, rawCfg json.RawMessage) (ports.ChainAdapter, error) {
	r.mu.RLock()
	factory, ok := r.factories[chainType]
	r.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("chain adapter %q not registered", chainType)
	}
	return factory(rawCfg)
}

// ScopeFactory 定义根据任务参数 JSON 创建 Scope 实例的工厂函数签名。
// ScopeFactory constructs a Scope instance from raw JSON task parameters.
type ScopeFactory func(params json.RawMessage) (ports.Scope, error)

// ScopeRegistry 维护 scope_name 到 ScopeFactory 的编译期静态注册表。
// ScopeRegistry maintains a compile-time static registry mapping scope names to ScopeFactory functions.
type ScopeRegistry struct {
	// 读写锁，保护工厂映射表并发访问安全。
	// Read-write mutex protecting the factory map.
	mu sync.RWMutex
	// Scope 名称到工厂函数的映射表。
	// Map of scope name to factory function.
	factories map[string]ScopeFactory
}

// NewScopeRegistry 创建一个空的 ScopeRegistry。
// NewScopeRegistry creates an empty ScopeRegistry.
func NewScopeRegistry() *ScopeRegistry {
	return &ScopeRegistry{factories: make(map[string]ScopeFactory)}
}

// Register 注册指定名称的 Scope 工厂；重复注册或参数为空时返回错误。
// Register registers a scope factory by name, returning an error on duplicates or nil factory.
func (r *ScopeRegistry) Register(name string, factory ScopeFactory) error {
	if name == "" {
		return fmt.Errorf("scope name must not be empty")
	}
	if factory == nil {
		return fmt.Errorf("scope factory for %q must not be nil", name)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.factories[name]; exists {
		return fmt.Errorf("scope %q already registered", name)
	}
	r.factories[name] = factory
	return nil
}

// Build 根据 Scope 名称与参数 JSON 构建 Scope 实例。
// Build constructs a Scope instance for the given name and raw JSON parameters.
func (r *ScopeRegistry) Build(name string, params json.RawMessage) (ports.Scope, error) {
	r.mu.RLock()
	factory, ok := r.factories[name]
	r.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("scope %q not registered", name)
	}
	return factory(params)
}

// decoderKey 以 (chainType, name, version) 三元组唯一标识一个解释器实现。
// decoderKey uniquely identifies a decoder implementation by (chainType, name, version).
type decoderKey struct {
	// 所属链家族类型（evm / tron / solana）。
	// Chain family identifier.
	chainType model.ChainType
	// 解码器名称（如 erc20_transfer）。
	// Decoder name.
	name string
	// 解码器版本号（如 v1）。
	// Decoder version string.
	version string
}

// DecoderRegistry 维护带版本区分的 Decoder 编译期静态注册表。
// DecoderRegistry maintains a versioned compile-time static registry of Decoder implementations.
type DecoderRegistry struct {
	// 读写锁，保护解码器映射表并发安全。
	// Read-write mutex protecting the decoder map.
	mu sync.RWMutex
	// (chainType, name, version) 到 Decoder 实例的映射表。
	// Map of versioned decoder keys to instances.
	decoders map[decoderKey]ports.Decoder
}

// NewDecoderRegistry 创建一个空的 DecoderRegistry。
// NewDecoderRegistry creates an empty DecoderRegistry.
func NewDecoderRegistry() *DecoderRegistry {
	return &DecoderRegistry{decoders: make(map[decoderKey]ports.Decoder)}
}

// Register 注册一个 Decoder；若相同 (chainType, name, version) 已存在则返回错误。
// Register registers a Decoder, returning an error if the same (chainType, name, version) already exists.
func (r *DecoderRegistry) Register(dec ports.Decoder) error {
	if dec == nil {
		return fmt.Errorf("decoder must not be nil")
	}
	if dec.ChainType() == "" || dec.Name() == "" || dec.Version() == "" {
		return fmt.Errorf("decoder chainType, name, and version must all be non-empty")
	}
	k := decoderKey{chainType: dec.ChainType(), name: dec.Name(), version: dec.Version()}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.decoders[k]; exists {
		return fmt.Errorf("decoder %s/%s@%s already registered", k.chainType, k.name, k.version)
	}
	r.decoders[k] = dec
	return nil
}

// Get 按 (chainType, name, version) 查找已注册的 Decoder。
// Get returns the registered Decoder matching (chainType, name, version).
func (r *DecoderRegistry) Get(chainType model.ChainType, name, version string) (ports.Decoder, error) {
	k := decoderKey{chainType: chainType, name: name, version: version}
	r.mu.RLock()
	dec, ok := r.decoders[k]
	r.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("decoder %s/%s@%s not registered", k.chainType, k.name, k.version)
	}
	return dec, nil
}

// ListKeys 返回按字典序排列的所有已注册 Decoder 标识（格式：chainType/name@version）。
// ListKeys returns all registered decoder identifiers sorted lexicographically as chainType/name@version.
func (r *DecoderRegistry) ListKeys() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	keys := make([]string, 0, len(r.decoders))
	for k := range r.decoders {
		keys = append(keys, fmt.Sprintf("%s/%s@%s", k.chainType, k.name, k.version))
	}
	sort.Strings(keys)
	return keys
}
