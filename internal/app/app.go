package app

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/yinfengjiujian/multi-chain-indexer/internal/chains/evm/decoder"
	soldecoder "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/solana/decoder"
	trondecoder "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/tron/decoder"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/config"
	coreerrors "github.com/yinfengjiujian/multi-chain-indexer/internal/core/errors"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/ports"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/engine/registry"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/engine/runner"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/engine/scope"
)

// Mode 定义进程运行模式：all（索引+API）、indexer（仅索引）或 api（仅查询服务）。
// Mode defines the process runtime mode: all, indexer, or api.
type Mode string

const (
	// ModeAll 同时运行索引器与 HTTP API 服务。
	// ModeAll runs both the indexer loop and the HTTP API server.
	ModeAll Mode = "all"
	// ModeIndexer 仅运行索引器任务。
	// ModeIndexer runs only the indexer workload.
	ModeIndexer Mode = "indexer"
	// ModeAPI 仅运行对外 HTTP API 服务。
	// ModeAPI runs only the HTTP API server.
	ModeAPI Mode = "api"
)

// ParseMode 校验并归一化 --mode 启动参数。
// ParseMode validates and normalizes the --mode CLI flag value.
func ParseMode(raw string) (Mode, error) {
	switch Mode(strings.ToLower(strings.TrimSpace(raw))) {
	case ModeAll:
		return ModeAll, nil
	case ModeIndexer:
		return ModeIndexer, nil
	case ModeAPI:
		return ModeAPI, nil
	default:
		return "", fmt.Errorf("%w: invalid mode %q (must be all, indexer, or api)", coreerrors.ErrFatalConfig, raw)
	}
}

// Registries 汇集编译期静态注册的 Scope 与 Decoder 注册表。
// Registries groups the statically registered Scope and Decoder registries.
type Registries struct {
	// 过滤规则工厂注册表（full / contract / address / composite）。
	// Registry of task scope factories.
	Scopes *registry.ScopeRegistry
	// 事件解码器注册表（按 chainType/name@version 索引）。
	// Registry of versioned decoders keyed by chainType/name@version.
	Decoders *registry.DecoderRegistry
}

// BuildDefaultRegistries 创建并注册内置 Scope 与多链（EVM / TRON / Solana）解码器。
// BuildDefaultRegistries creates and populates the built-in Scope and multi-chain (EVM / TRON / Solana) Decoder registries.
func BuildDefaultRegistries() (*Registries, error) {
	scopes := registry.NewScopeRegistry()
	if err := scope.RegisterBuiltins(scopes); err != nil {
		return nil, err
	}
	decoders := registry.NewDecoderRegistry()
	if err := decoders.Register(decoder.NewNativeTransferDecoder()); err != nil {
		return nil, err
	}
	if err := decoders.Register(decoder.NewERC20TransferDecoder()); err != nil {
		return nil, err
	}
	if err := decoders.Register(decoder.NewERC721TransferDecoder()); err != nil {
		return nil, err
	}
	if err := decoders.Register(trondecoder.NewTRC20TransferDecoder()); err != nil {
		return nil, err
	}
	if err := decoders.Register(trondecoder.NewTRXTransferDecoder()); err != nil {
		return nil, err
	}
	if err := decoders.Register(soldecoder.NewSPLTransferDecoder()); err != nil {
		return nil, err
	}
	if err := decoders.Register(soldecoder.NewSOLTransferDecoder()); err != nil {
		return nil, err
	}
	return &Registries{Scopes: scopes, Decoders: decoders}, nil
}

// VerifyNetworkIdentity 在启动阶段强校验节点返回的 chain_id 与创世哈希，防止跨网络混库写脏数据。
// VerifyNetworkIdentity validates RPC chain ID and genesis hash at startup to prevent cross-network data corruption.
func VerifyNetworkIdentity(ctx context.Context, adapter ports.ChainAdapter, expectedChainID, expectedGenesisHash string) (model.NetworkIdentity, error) {
	ident, err := adapter.NetworkIdentity(ctx)
	if err != nil {
		return model.NetworkIdentity{}, err
	}
	if exp := strings.TrimSpace(expectedChainID); exp != "" && ident.NativeChainID != exp {
		return model.NetworkIdentity{}, fmt.Errorf("%w: network %q chain_id mismatch (expected=%s actual=%s)",
			coreerrors.ErrNetworkMismatch, adapter.Network(), exp, ident.NativeChainID)
	}
	if expGen := strings.ToLower(strings.TrimSpace(expectedGenesisHash)); expGen != "" && strings.ToLower(ident.GenesisHash) != expGen {
		return model.NetworkIdentity{}, fmt.Errorf("%w: network %q genesis_hash mismatch (expected=%s actual=%s)",
			coreerrors.ErrNetworkMismatch, adapter.Network(), expGen, ident.GenesisHash)
	}
	return ident, nil
}

// BuildTaskBindings 根据单链配置将所有已启用任务装配为 runner.TaskBinding 切片。
// BuildTaskBindings resolves all enabled tasks for a chain config into runner.TaskBinding values.
func BuildTaskBindings(ch config.ChainConfig, regs *Registries) ([]runner.TaskBinding, error) {
	if regs == nil || regs.Scopes == nil || regs.Decoders == nil {
		return nil, fmt.Errorf("%w: registries must be initialized", coreerrors.ErrFatalConfig)
	}
	// 遍历配置中的任务列表，仅装配 enabled: true 的任务。
	// Iterate over configured tasks and assemble only those with enabled: true.
	var bindings []runner.TaskBinding
	for _, task := range ch.Tasks {
		if !task.Enabled {
			continue
		}
		// 将 YAML 里的 map[string]any 参数序列化为 json.RawMessage，交给 ScopeRegistry 工厂按类型解析。
		// Marshal scope_params to json.RawMessage so ScopeRegistry factories can unmarshal typed structs.
		var rawParams json.RawMessage
		if len(task.ScopeParams) > 0 {
			encoded, err := json.Marshal(task.ScopeParams)
			if err != nil {
				return nil, fmt.Errorf("%w: marshal scope_params for task %q: %v", coreerrors.ErrFatalConfig, task.TaskKey, err)
			}
			rawParams = encoded
		}
		// 通过注册表构建任务过滤 Scope（full / contract / address / composite）。
		// Instantiate the task Scope from ScopeRegistry.
		sc, err := regs.Scopes.Build(task.Scope, rawParams)
		if err != nil {
			return nil, fmt.Errorf("%w: build scope for task %q: %v", coreerrors.ErrFatalConfig, task.TaskKey, err)
		}
		// 通过注册表查找并绑定固定版本的 Decoder（确保历史重放语义不变）。
		// Resolve the pinned-version Decoder from DecoderRegistry for deterministic replay.
		dec, err := regs.Decoders.Get(ch.Adapter, task.Decoder, task.DecoderVersion)
		if err != nil {
			return nil, fmt.Errorf("%w: resolve decoder for task %q: %v", coreerrors.ErrFatalConfig, task.TaskKey, err)
		}
		bindings = append(bindings, runner.TaskBinding{
			TaskKey:    task.TaskKey,
			StartBlock: task.StartBlock,
			Scope:      sc,
			Decoder:    dec,
		})
	}
	return bindings, nil
}
