package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	coreerrors "github.com/yinfengjiujian/multi-chain-indexer/internal/core/errors"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
)

// TestLoadYAMLRepoConfigs 验证仓库内置的 config/test/production YAML 模板可正常分层加载与校验。
// TestLoadYAMLRepoConfigs verifies the repository's config, test, and production YAML templates load and validate properly.
func TestLoadYAMLRepoConfigs(t *testing.T) {
	t.Setenv("APP_ENV", "")
	t.Setenv("TEST_DATABASE_DSN", "postgres://user:pass@127.0.0.1:15432/test?sslmode=disable")
	t.Setenv("SEPOLIA_RPC_URL", "https://sepolia.example.com")
	t.Setenv("TRON_NILE_RPC_URL", "https://nile.example.com")
	t.Setenv("ETH_MAINNET_RPC_URL", "https://eth-mainnet.example.com")
	t.Setenv("TRON_MAINNET_RPC_URL", "https://tron-mainnet.example.com")
	t.Setenv("PROD_DATABASE_DSN", "postgres://user:pass@127.0.0.1:5432/prod?sslmode=disable")

	basePath := filepath.Join("..", "..", "configs", "config.yaml")
	testPath := filepath.Join("..", "..", "configs", "test.yaml")
	prodPath := filepath.Join("..", "..", "configs", "production.yaml")

	t.Run("test template", func(t *testing.T) {
		cfg, err := LoadYAML(basePath, testPath)
		if err != nil {
			t.Fatalf("LoadYAML(test) failed: %v", err)
		}
		if cfg.Environment != model.EnvTest {
			t.Fatalf("expected env=test, got %q", cfg.Environment)
		}
		if cfg.Server.Addr != ":18080" || cfg.Database.ConnMaxLifetime != 30*time.Minute {
			t.Fatalf("unexpected merged defaults: server=%+v db=%+v", cfg.Server, cfg.Database)
		}
		if len(cfg.Chains) != 3 || cfg.Chains[0].RPCURL != "https://sepolia.example.com" {
			t.Fatalf("unexpected chains: %+v", cfg.Chains)
		}
	})

	t.Run("production template", func(t *testing.T) {
		cfg, err := LoadYAML(basePath, prodPath)
		if err != nil {
			t.Fatalf("LoadYAML(production) failed: %v", err)
		}
		if cfg.Environment != model.EnvProduction || cfg.Logging.Format != "json" {
			t.Fatalf("unexpected prod config: env=%q format=%q", cfg.Environment, cfg.Logging.Format)
		}
		if cfg.Database.MaxOpenConns != 40 || cfg.Database.MaxIdleConns != 10 {
			t.Fatalf("expected prod pool overrides (40/10), got %d/%d", cfg.Database.MaxOpenConns, cfg.Database.MaxIdleConns)
		}
	})
}

// TestLoadYAMLLayeringAndLiteralDollar 验证分层覆盖与 ${ENV_VAR} 精确替换（不破坏含 $ 的密码）。
// TestLoadYAMLLayeringAndLiteralDollar verifies layered overrides and exact ${ENV_VAR} expansion without mangling literal $ in secrets.
func TestLoadYAMLLayeringAndLiteralDollar(t *testing.T) {
	dir := t.TempDir()
	baseFile := writeTempYAML(t, dir, "base.yaml", `
server:
  addr: ":19090"
  read_timeout: 20s
logging:
  level: warn
`)
	envFile := writeTempYAML(t, dir, "env.yaml", `
environment: test
database:
  dsn: ${TEST_DSN}
chains:
  - key: ethereum-sepolia
    adapter: evm
    enabled: true
    rpc_url: ${TEST_RPC}
    expected_chain_id: "11155111"
    batch_size: 25
    header_batch_size: 10
    poll_interval: 3s
    rpc_timeout: 10s
    rpc_max_retries: 2
    tasks: []
`)
	secretDSN := "postgres://u:pa$sw$ord@127.0.0.1:5432/db"
	t.Setenv("APP_ENV", "test")
	t.Setenv("TEST_DSN", secretDSN)
	t.Setenv("TEST_RPC", "https://rpc.example.com")

	cfg, err := LoadYAML(baseFile, envFile)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Server.Addr != ":19090" || cfg.Server.ReadTimeout != 20*time.Second || cfg.Server.WriteTimeout != 15*time.Second {
		t.Fatalf("unexpected merged server config: %+v", cfg.Server)
	}
	if cfg.Logging.Level != "warn" || cfg.Logging.Format != "text" {
		t.Fatalf("unexpected merged logging config: %+v", cfg.Logging)
	}
	if cfg.Database.DSN != secretDSN {
		t.Fatalf("DSN mismatch: got %q", cfg.Database.DSN)
	}
}

// TestLoadYAMLMultiRPCAndGapPolicy 验证 rpc_urls 占位符展开、去重、空值过滤及 gap_policy 强校验。
// TestLoadYAMLMultiRPCAndGapPolicy verifies rpc_urls expansion, deduplication, empty stripping, and gap_policy validation.
func TestLoadYAMLMultiRPCAndGapPolicy(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PRIMARY_RPC", "https://primary.example.com")
	t.Setenv("BACKUP_RPC", "https://archive.example.com")
	t.Setenv("UNSET_RPC", "")

	envFile := writeTempYAML(t, dir, "failover.yaml", `
environment: test
chains:
  - key: ethereum-sepolia
    adapter: evm
    enabled: true
    rpc_url: ${PRIMARY_RPC}
    rpc_urls:
      - ${PRIMARY_RPC}
      - ${UNSET_RPC}
      - ${BACKUP_RPC}
    gap_policy: skip_and_record
    expected_chain_id: "11155111"
    batch_size: 10
    header_batch_size: 10
    poll_interval: 12s
    rpc_timeout: 10s
    tasks: []
`)
	cfg, err := LoadYAML("", envFile)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	urls := cfg.Chains[0].EffectiveRPCURLs()
	if len(urls) != 2 || urls[0] != "https://primary.example.com" || urls[1] != "https://archive.example.com" {
		t.Fatalf("unexpected effective rpc urls: %v", urls)
	}
	if cfg.Chains[0].GapPolicy != model.GapPolicySkipAndRecord {
		t.Fatalf("unexpected gap_policy: %q", cfg.Chains[0].GapPolicy)
	}

	badFile := writeTempYAML(t, dir, "bad_gap.yaml", `
environment: test
chains:
  - key: ethereum-sepolia
    adapter: evm
    enabled: true
    rpc_urls:
      - ${BACKUP_RPC}
    gap_policy: unknown_policy
    expected_chain_id: "11155111"
    batch_size: 10
    header_batch_size: 10
    poll_interval: 12s
    rpc_timeout: 10s
    tasks: []
`)
	if _, err := LoadYAML("", badFile); !errors.Is(err, coreerrors.ErrFatalConfig) {
		t.Fatalf("expected ErrFatalConfig for invalid gap_policy, got: %v", err)
	}
}

// TestLoadYAMLValidationFailures 使用表驱动用例验证各类 Fail-Fast 配置错误与 ErrFatalConfig 分类。
// TestLoadYAMLValidationFailures uses table-driven cases to verify fail-fast config errors wrap ErrFatalConfig.
func TestLoadYAMLValidationFailures(t *testing.T) {
	cases := []struct {
		name    string
		yaml    string
		appEnv  string
		wantSub string
	}{
		{
			name: "unknown field rejected",
			yaml: `
environment: test
unknown_key: true
`,
			wantSub: "parse config",
		},
		{
			name: "invalid environment",
			yaml: `
environment: staging
`,
			wantSub: "invalid environment",
		},
		{
			name: "APP_ENV mismatch",
			yaml: `
environment: test
`,
			appEnv:  "production",
			wantSub: "conflicts with config environment",
		},
		{
			name: "production requires database dsn",
			yaml: `
environment: production
database:
  dsn: ${MISSING_PROD_DSN}
`,
			wantSub: "database.dsn must not be empty in production",
		},
		{
			name: "enabled evm chain requires rpc_url",
			yaml: `
environment: test
chains:
  - key: sepolia
    adapter: evm
    enabled: true
    rpc_url: ${MISSING_RPC}
    expected_chain_id: "11155111"
    batch_size: 10
    header_batch_size: 10
    poll_interval: 5s
    rpc_timeout: 5s
`,
			wantSub: "must have non-empty rpc_url",
		},
		{
			name: "enabled evm chain requires expected_chain_id",
			yaml: `
environment: test
chains:
  - key: sepolia
    adapter: evm
    enabled: true
    rpc_url: "https://rpc.example.com"
    batch_size: 10
    header_batch_size: 10
    poll_interval: 5s
    rpc_timeout: 5s
`,
			wantSub: "expected_chain_id",
		},
		{
			name: "duplicate chain key",
			yaml: `
environment: test
chains:
  - key: dup
    adapter: evm
  - key: dup
    adapter: evm
`,
			wantSub: "duplicate chain key",
		},
		{
			name: "duplicate task key",
			yaml: `
environment: test
chains:
  - key: c1
    adapter: evm
    tasks:
      - task_key: t1
        decoder: erc20
        decoder_version: v1
        scope: full
      - task_key: t1
        decoder: erc20
        decoder_version: v1
        scope: full
`,
			wantSub: "duplicate task_key",
		},
		{
			name: "pool idle exceeds max open",
			yaml: `
environment: test
database:
  max_open_conns: 5
  max_idle_conns: 10
`,
			wantSub: "max_idle_conns",
		},
		{
			name: "invalid logging format",
			yaml: `
environment: test
logging:
  level: info
  format: xml
`,
			wantSub: "invalid logging.format",
		},
	}

	dir := t.TempDir()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("APP_ENV", tc.appEnv)
			t.Setenv("MISSING_PROD_DSN", "")
			t.Setenv("MISSING_RPC", "")
			envFile := writeTempYAML(t, dir, strings.ReplaceAll(tc.name, " ", "_")+".yaml", tc.yaml)

			_, err := LoadYAML("", envFile)
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantSub)
			}
			if !errors.Is(err, coreerrors.ErrFatalConfig) {
				t.Fatalf("expected ErrFatalConfig, got: %v", err)
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("expected error containing %q, got: %v", tc.wantSub, err)
			}
		})
	}
}

// writeTempYAML 在临时测试目录中写入 YAML 文件并返回其绝对路径。
// writeTempYAML writes a YAML file inside a temporary test directory and returns its path.
func writeTempYAML(t *testing.T, dir, name, content string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatalf("write temp yaml %s: %v", p, err)
	}
	return p
}
