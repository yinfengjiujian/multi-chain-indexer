package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"time"

	coreerrors "github.com/yinfengjiujian/multi-chain-indexer/internal/core/errors"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"gopkg.in/yaml.v3"
)

// envPlaceholderRE 匹配 ${ENV_VAR} 占位符，避免误替换密码中的普通 $ 字符。
// envPlaceholderRE matches ${ENV_VAR} placeholders so literal $ characters in secrets are preserved.
var envPlaceholderRE = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

// AppConfig 封装 V2 多环境多链 YAML 配置（支持基础默认层 + 环境层 + 环境变量占位符展开）。
// AppConfig holds the V2 multi-environment, multi-chain YAML configuration with layered loading and env placeholder expansion.
type AppConfig struct {
	// 运行环境标识（test 或 production，不可与 APP_ENV 冲突）。
	// Runtime environment identifier (test or production).
	Environment model.Environment `yaml:"environment"`
	// 数据库连接与连接池配置。
	// Database connectivity and pool settings.
	Database DatabaseConfig `yaml:"database"`
	// HTTP API 服务配置。
	// HTTP API server settings.
	Server ServerConfig `yaml:"server"`
	// 结构化日志配置。
	// Structured logging settings.
	Logging LoggingConfig `yaml:"logging"`
	// 挂载的区块链网络配置列表。
	// Configured chain networks.
	Chains []ChainConfig `yaml:"chains"`
}

// DatabaseConfig 描述 PostgreSQL 连接池与连接串配置。
// DatabaseConfig defines PostgreSQL connection string and pool settings.
type DatabaseConfig struct {
	// PostgreSQL 连接串（通过 ${ENV_VAR} 注入；test 留空退回内存）。
	// PostgreSQL DSN (empty falls back to memory only in test).
	DSN string `yaml:"dsn"`
	// 连接池最大打开连接数。
	// Maximum open connections.
	MaxOpenConns int `yaml:"max_open_conns"`
	// 连接池最大空闲连接数（不得超过 MaxOpenConns）。
	// Maximum idle connections.
	MaxIdleConns int `yaml:"max_idle_conns"`
	// 单个连接最长复用寿命。
	// Maximum connection reuse lifetime.
	ConnMaxLifetime time.Duration `yaml:"conn_max_lifetime"`
}

// ServerConfig 描述 HTTP API 服务监听与超时配置。
// ServerConfig defines HTTP API listen address and timeout settings.
type ServerConfig struct {
	// HTTP 监听地址（本地默认 :18080）。
	// Listen address.
	Addr string `yaml:"addr"`
	// 读取完整请求的超时时间。
	// Request read timeout.
	ReadTimeout time.Duration `yaml:"read_timeout"`
	// 写入完整响应的超时时间。
	// Response write timeout.
	WriteTimeout time.Duration `yaml:"write_timeout"`
}

// LoggingConfig 描述日志级别与输出格式（text 或 json）。
// LoggingConfig defines log verbosity level and output format (text or json).
type LoggingConfig struct {
	// 日志级别（debug / info / warn / error）。
	// Log verbosity level.
	Level string `yaml:"level"`
	// 输出格式（text 或 json）。
	// Log format (text or json).
	Format string `yaml:"format"`
}

// ChainConfig 描述单条链网络的适配器连接参数、最终性策略与挂载任务列表。
// ChainConfig defines adapter connectivity, finality policy, and tasks for a single chain network.
type ChainConfig struct {
	// 全局唯一网络键名（如 ethereum-sepolia）。
	// Globally unique network key.
	Key string `yaml:"key"`
	// 适配器家族类型（evm / tron / solana）。
	// Chain adapter family type.
	Adapter model.ChainType `yaml:"adapter"`
	// 是否启用本条链采集。
	// Whether this chain is enabled.
	Enabled bool `yaml:"enabled"`
	// 主 RPC 节点地址（兼容单节点配置，通过 ${ENV_VAR} 注入，禁止硬编码密钥）。
	// Primary RPC endpoint URL injected via env var (kept for backward compatibility).
	RPCURL string `yaml:"rpc_url"`
	// 可选备用/归档 RPC 节点列表（按优先级排序；遇限流、超时、-32701 或 4444 时自动故障切换）。
	// Optional ordered backup/archive RPC URLs for automatic failover on rate limits, timeouts, -32701, or 4444.
	RPCURLs []string `yaml:"rpc_urls"`
	// 全部节点均裁剪历史（4444）时的缺口处理策略（halt 默认停机告警 / skip_and_record 登记 sync_gap 并跳过）。
	// Gap handling policy when all endpoints report pruned history (halt or skip_and_record).
	GapPolicy string `yaml:"gap_policy"`
	// 启动强校验的期望链 ID（如 EVM Sepolia=11155111）。
	// Expected native chain ID checked on startup.
	ExpectedChainID string `yaml:"expected_chain_id"`
	// Solana 等链使用的确认级别（confirmed / finalized）。
	// Commitment level for chains like Solana.
	Commitment string `yaml:"commitment"`
	// 安全头确认数缓冲（latest - confirmations）。
	// Confirmation lag behind chain head.
	Confirmations uint64 `yaml:"confirmations"`
	// 是否优先追链原生 finalized 标签。
	// Whether to follow the native finalized tag.
	UseFinalizedHead bool `yaml:"use_finalized_head"`
	// 自动回滚最大深度阈值（超过触发 ErrReorgTooDeep）。
	// Maximum automatic rollback depth.
	MaxReorgDepth uint64 `yaml:"max_reorg_depth"`
	// 单轮同步最大区块数。
	// Maximum blocks processed per sync cycle.
	BatchSize uint64 `yaml:"batch_size"`
	// 单次 JSON-RPC Batch 拉取区块头上限。
	// Max block headers per JSON-RPC batch call.
	HeaderBatchSize uint64 `yaml:"header_batch_size"`
	// 追平安全头后的轮询间隔。
	// Poll interval when caught up.
	PollInterval time.Duration `yaml:"poll_interval"`
	// 单次 RPC 调用超时时间。
	// Per-request RPC timeout.
	RPCTimeout time.Duration `yaml:"rpc_timeout"`
	// 可重试 RPC 错误的最大退避重试次数。
	// Max retries for retryable RPC errors.
	RPCMaxRetries int `yaml:"rpc_max_retries"`
	// 挂载在该链下的索引任务列表。
	// Indexing tasks sharing this chain's fetch loop.
	Tasks []TaskConfig `yaml:"tasks"`
}

// TaskConfig 描述挂在某条链网络下的单个索引任务配置。
// TaskConfig defines a single indexing task attached to a chain network.
type TaskConfig struct {
	// 网络内唯一任务标识（对应 indexer_cursor.task_key）。
	// Unique task key.
	TaskKey string `yaml:"task_key"`
	// 绑定的解码器名称。
	// Bound decoder name.
	Decoder string `yaml:"decoder"`
	// 绑定的解码器版本。
	// Bound decoder version.
	DecoderVersion string `yaml:"decoder_version"`
	// 过滤规则名称（full / contract / address / composite）。
	// Scope filter name.
	Scope string `yaml:"scope"`
	// 过滤规则参数（序列化为 JSON 传给 Scope 工厂）。
	// Scope initialization parameters.
	ScopeParams map[string]any `yaml:"scope_params"`
	// 首次无游标时的起始区块高度（0 表示从安全头开始）。
	// Initial start block height (0 starts at safe head).
	StartBlock uint64 `yaml:"start_block"`
	// 是否启用该任务。
	// Whether this task is enabled.
	Enabled bool `yaml:"enabled"`
}

// defaultAppConfig 提供合理的跨环境基础默认值，避免零值结构体导致误配。
// defaultAppConfig provides safe baseline defaults before YAML layers are applied.
func defaultAppConfig() AppConfig {
	return AppConfig{
		Database: DatabaseConfig{
			MaxOpenConns:    20,
			MaxIdleConns:    5,
			ConnMaxLifetime: 30 * time.Minute,
		},
		Server: ServerConfig{
			Addr:         ":18080",
			ReadTimeout:  10 * time.Second,
			WriteTimeout: 15 * time.Second,
		},
		Logging: LoggingConfig{
			Level:  "info",
			Format: "text",
		},
	}
}

// LoadYAML 按顺序加载基础配置（可选）与环境配置，展开 ${ENV_VAR} 占位符并执行 Fail-Fast 校验。
// LoadYAML loads an optional base YAML file followed by an environment YAML file, expands ${ENV_VAR} placeholders, and validates fail-fast.
func LoadYAML(basePath, envPath string) (AppConfig, error) {
	if strings.TrimSpace(envPath) == "" {
		return AppConfig{}, fmt.Errorf("%w: environment config path must not be empty", coreerrors.ErrFatalConfig)
	}

	// 1) 从安全的硬编码基础默认值起步，避免结构体零值造成误配。
	// 1) Start from safe baseline defaults to avoid accidental zero-value misconfiguration.
	cfg := defaultAppConfig()
	// 2) 先加载公共默认文件（如 configs/config.yaml）。
	// 2) Load the shared base defaults YAML file (e.g. configs/config.yaml).
	if strings.TrimSpace(basePath) != "" {
		if err := loadYAMLInto(basePath, &cfg); err != nil {
			return AppConfig{}, err
		}
	}
	// 3) 再加载环境文件（如 configs/test.yaml），仅覆盖其中声明过的字段。
	// 3) Overlay the environment YAML file (e.g. configs/test.yaml), overriding declared fields.
	if err := loadYAMLInto(envPath, &cfg); err != nil {
		return AppConfig{}, err
	}

	// 4) 解析完 YAML 后再替换 ${ENV_VAR} 占位符，防止密码里的特殊字符破坏 YAML 语法。
	// 4) Expand ${ENV_VAR} placeholders after YAML parsing so special chars in secrets cannot break syntax.
	cfg.expandPlaceholders()
	// 5) 执行 Fail-Fast 强校验，有任何非法配置或生产红线缺失直接返回 ErrFatalConfig。
	// 5) Validate fail-fast rules, wrapping any failure with ErrFatalConfig.
	if err := cfg.Validate(); err != nil {
		return AppConfig{}, err
	}
	return cfg, nil
}

// loadYAMLInto 读取指定 YAML 文件并以 KnownFields 严格模式合并到 dst 中。
// loadYAMLInto reads a YAML file and strictly unmarshals it into dst with unknown-field rejection.
func loadYAMLInto(path string, dst *AppConfig) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("%w: read config %q: %v", coreerrors.ErrFatalConfig, path, err)
	}

	// KnownFields(true) 可第一时间发现 YAML 拼写错误，防止配置静默失效。
	// KnownFields(true) catches typos in YAML keys immediately instead of silently ignoring them.
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(dst); err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("%w: parse config %q: %v", coreerrors.ErrFatalConfig, path, err)
	}
	return nil
}

// expandPlaceholders 仅在 YAML 解析完成后展开敏感与连接字段中的 ${ENV_VAR}，避免破坏 YAML 语法或注入。
// expandPlaceholders expands ${ENV_VAR} tokens after YAML parsing to avoid syntax breakage or YAML injection.
func (c *AppConfig) expandPlaceholders() {
	c.Database.DSN = strings.TrimSpace(expandEnvBraces(c.Database.DSN))
	c.Server.Addr = strings.TrimSpace(expandEnvBraces(c.Server.Addr))
	c.Logging.Level = strings.ToLower(strings.TrimSpace(expandEnvBraces(c.Logging.Level)))
	c.Logging.Format = strings.ToLower(strings.TrimSpace(expandEnvBraces(c.Logging.Format)))
	for i := range c.Chains {
		c.Chains[i].RPCURL = strings.TrimSpace(expandEnvBraces(c.Chains[i].RPCURL))
		if len(c.Chains[i].RPCURLs) > 0 {
			expanded := make([]string, 0, len(c.Chains[i].RPCURLs))
			for _, raw := range c.Chains[i].RPCURLs {
				if u := strings.TrimSpace(expandEnvBraces(raw)); u != "" {
					expanded = append(expanded, u)
				}
			}
			c.Chains[i].RPCURLs = expanded
		}
		c.Chains[i].GapPolicy = strings.ToLower(strings.TrimSpace(expandEnvBraces(c.Chains[i].GapPolicy)))
		c.Chains[i].ExpectedChainID = strings.TrimSpace(expandEnvBraces(c.Chains[i].ExpectedChainID))
	}
}

// expandEnvBraces 将字符串中的 ${NAME} 替换为对应环境变量值（未设置时替换为空串）。
// expandEnvBraces replaces ${NAME} tokens with their environment variable values (empty string if unset).
func expandEnvBraces(s string) string {
	return envPlaceholderRE.ReplaceAllStringFunc(s, func(match string) string {
		name := match[2 : len(match)-1]
		return os.Getenv(name)
	})
}

// Validate 执行启动期 Fail-Fast 强校验；错误信息绝不回显 DSN 或 RPC URL 明文。
// Validate enforces fail-fast startup rules without ever echoing raw DSN or RPC URL values.
func (c *AppConfig) Validate() error {
	if c.Environment != model.EnvTest && c.Environment != model.EnvProduction {
		return fmt.Errorf("%w: invalid environment %q (must be %q or %q)",
			coreerrors.ErrFatalConfig, c.Environment, model.EnvTest, model.EnvProduction)
	}
	if appEnv := strings.TrimSpace(os.Getenv("APP_ENV")); appEnv != "" && model.Environment(appEnv) != c.Environment {
		return fmt.Errorf("%w: APP_ENV=%q conflicts with config environment=%q",
			coreerrors.ErrFatalConfig, appEnv, c.Environment)
	}

	if err := c.validateDatabase(); err != nil {
		return err
	}
	if err := c.validateServer(); err != nil {
		return err
	}
	if err := c.validateLogging(); err != nil {
		return err
	}
	return c.validateChains()
}

// validateDatabase 校验数据库连接池参数及生产环境 DSN 必填红线。
// validateDatabase checks connection pool bounds and requires a non-empty DSN in production.
func (c *AppConfig) validateDatabase() error {
	if c.Environment == model.EnvProduction && c.Database.DSN == "" {
		return fmt.Errorf("%w: database.dsn must not be empty in production", coreerrors.ErrFatalConfig)
	}
	if c.Database.MaxOpenConns < 0 || c.Database.MaxIdleConns < 0 {
		return fmt.Errorf("%w: database pool connection counts must be >= 0", coreerrors.ErrFatalConfig)
	}
	if c.Database.MaxOpenConns > 0 && c.Database.MaxIdleConns > c.Database.MaxOpenConns {
		return fmt.Errorf("%w: database.max_idle_conns (%d) must not exceed max_open_conns (%d)",
			coreerrors.ErrFatalConfig, c.Database.MaxIdleConns, c.Database.MaxOpenConns)
	}
	if c.Database.ConnMaxLifetime < 0 {
		return fmt.Errorf("%w: database.conn_max_lifetime must be >= 0", coreerrors.ErrFatalConfig)
	}
	return nil
}

// validateServer 校验 HTTP 监听地址和读写超时参数。
// validateServer checks the HTTP listen address and read/write timeouts.
func (c *AppConfig) validateServer() error {
	if c.Server.Addr == "" {
		return fmt.Errorf("%w: server.addr must not be empty", coreerrors.ErrFatalConfig)
	}
	if c.Server.ReadTimeout <= 0 || c.Server.WriteTimeout <= 0 {
		return fmt.Errorf("%w: server.read_timeout and server.write_timeout must be > 0", coreerrors.ErrFatalConfig)
	}
	return nil
}

// validateLogging 校验日志级别和格式枚举值。
// validateLogging checks log level and format against allowed values.
func (c *AppConfig) validateLogging() error {
	switch c.Logging.Level {
	case "debug", "info", "warn", "error":
	default:
		return fmt.Errorf("%w: invalid logging.level %q", coreerrors.ErrFatalConfig, c.Logging.Level)
	}
	switch c.Logging.Format {
	case "text", "json":
	default:
		return fmt.Errorf("%w: invalid logging.format %q (must be text or json)", coreerrors.ErrFatalConfig, c.Logging.Format)
	}
	return nil
}

// validateChains 校验链网络唯一性、适配器类型、启用链必填项以及任务唯一性。
// validateChains checks chain key uniqueness, adapter types, required enabled-chain fields, and task key uniqueness.
func (c *AppConfig) validateChains() error {
	seenChains := make(map[string]struct{}, len(c.Chains))
	seenTasks := make(map[string]struct{})

	for _, ch := range c.Chains {
		key := strings.TrimSpace(ch.Key)
		if key == "" {
			return fmt.Errorf("%w: chain key must not be empty", coreerrors.ErrFatalConfig)
		}
		if _, dup := seenChains[key]; dup {
			return fmt.Errorf("%w: duplicate chain key %q", coreerrors.ErrFatalConfig, key)
		}
		seenChains[key] = struct{}{}

		switch ch.Adapter {
		case model.ChainTypeEVM, model.ChainTypeTRON, model.ChainTypeSolana:
		default:
			return fmt.Errorf("%w: chain %q has unsupported adapter %q", coreerrors.ErrFatalConfig, key, ch.Adapter)
		}

		if ch.Enabled {
			if err := validateEnabledChain(key, ch); err != nil {
				return err
			}
		}

		for _, task := range ch.Tasks {
			tk := strings.TrimSpace(task.TaskKey)
			if tk == "" {
				return fmt.Errorf("%w: chain %q has task with empty task_key", coreerrors.ErrFatalConfig, key)
			}
			if _, dup := seenTasks[tk]; dup {
				return fmt.Errorf("%w: duplicate task_key %q", coreerrors.ErrFatalConfig, tk)
			}
			seenTasks[tk] = struct{}{}

			if strings.TrimSpace(task.Decoder) == "" || strings.TrimSpace(task.DecoderVersion) == "" {
				return fmt.Errorf("%w: task %q must specify decoder and decoder_version", coreerrors.ErrFatalConfig, tk)
			}
			if strings.TrimSpace(task.Scope) == "" {
				return fmt.Errorf("%w: task %q must specify scope", coreerrors.ErrFatalConfig, tk)
			}
		}
	}
	return nil
}

// EffectiveRPCURLs 合并去重主节点 rpc_url 与备用节点 rpc_urls，保持配置优先级顺序。
// EffectiveRPCURLs merges and deduplicates rpc_url and rpc_urls while preserving priority order.
func (ch ChainConfig) EffectiveRPCURLs() []string {
	seen := make(map[string]struct{}, 1+len(ch.RPCURLs))
	out := make([]string, 0, 1+len(ch.RPCURLs))
	add := func(raw string) {
		u := strings.TrimSpace(raw)
		if u == "" {
			return
		}
		if _, dup := seen[u]; dup {
			return
		}
		seen[u] = struct{}{}
		out = append(out, u)
	}
	add(ch.RPCURL)
	for _, raw := range ch.RPCURLs {
		add(raw)
	}
	return out
}

// validateEnabledChain 校验已启用链网络的 RPC 地址、防混库标识与轮询/批量参数。
// validateEnabledChain validates RPC endpoint, chain identity expectation, and batch/polling fields for an enabled chain.
func validateEnabledChain(key string, ch ChainConfig) error {
	if len(ch.EffectiveRPCURLs()) == 0 {
		return fmt.Errorf("%w: enabled chain %q must have non-empty rpc_url or rpc_urls", coreerrors.ErrFatalConfig, key)
	}
	switch ch.GapPolicy {
	case "", model.GapPolicyHalt, model.GapPolicySkipAndRecord:
	default:
		return fmt.Errorf("%w: enabled chain %q has invalid gap_policy %q (must be %q or %q)",
			coreerrors.ErrFatalConfig, key, ch.GapPolicy, model.GapPolicyHalt, model.GapPolicySkipAndRecord)
	}
	if ch.Adapter == model.ChainTypeEVM && ch.ExpectedChainID == "" {
		return fmt.Errorf("%w: enabled evm chain %q must set expected_chain_id", coreerrors.ErrFatalConfig, key)
	}
	if ch.BatchSize == 0 || ch.HeaderBatchSize == 0 {
		return fmt.Errorf("%w: enabled chain %q batch_size and header_batch_size must be > 0", coreerrors.ErrFatalConfig, key)
	}
	if ch.PollInterval <= 0 || ch.RPCTimeout <= 0 {
		return fmt.Errorf("%w: enabled chain %q poll_interval and rpc_timeout must be > 0", coreerrors.ErrFatalConfig, key)
	}
	if ch.RPCMaxRetries < 0 {
		return fmt.Errorf("%w: enabled chain %q rpc_max_retries must be >= 0", coreerrors.ErrFatalConfig, key)
	}
	return nil
}
