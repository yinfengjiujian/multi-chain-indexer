package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config 封装索引器运行时配置，全部通过环境变量注入，避免在代码中硬编码 RPC Key 或数据库密码。
// Config holds the runtime configuration loaded from environment variables to avoid hardcoding RPC keys or database passwords.
type Config struct {
	RPCURL            string
	ContractAddresses []string
	StartBlock        uint64
	Confirmations     uint64
	BatchSize         uint64
	PollInterval      time.Duration
	DatabaseURL       string
	HTTPAddr          string
	CursorName        string
}

// LoadFromEnv 从环境变量加载配置并提供合理的测试网默认值。
// LoadFromEnv loads configuration from environment variables with sensible testnet defaults.
func LoadFromEnv() (Config, error) {
	cfg := Config{
		RPCURL:        getEnv("RPC_URL", "https://ethereum-sepolia-rpc.publicnode.com"),
		DatabaseURL:   strings.TrimSpace(os.Getenv("DATABASE_URL")),
		HTTPAddr:      getEnv("HTTP_ADDR", ":8080"),
		CursorName:    getEnv("CURSOR_NAME", "sepolia-erc20"),
		StartBlock:    0,
		Confirmations: 6,
		BatchSize:     100,
		PollInterval:  5 * time.Second,
	}

	if raw := strings.TrimSpace(os.Getenv("CONTRACT_ADDRESSES")); raw != "" {
		for _, part := range strings.Split(raw, ",") {
			if addr := strings.TrimSpace(part); addr != "" {
				cfg.ContractAddresses = append(cfg.ContractAddresses, strings.ToLower(addr))
			}
		}
	}

	var err error
	if cfg.StartBlock, err = getUintEnv("START_BLOCK", cfg.StartBlock); err != nil {
		return Config{}, err
	}
	if cfg.Confirmations, err = getUintEnv("CONFIRMATIONS", cfg.Confirmations); err != nil {
		return Config{}, err
	}
	if cfg.BatchSize, err = getUintEnv("BATCH_SIZE", cfg.BatchSize); err != nil {
		return Config{}, err
	}
	if cfg.BatchSize == 0 {
		return Config{}, fmt.Errorf("BATCH_SIZE must be >= 1")
	}

	if raw := strings.TrimSpace(os.Getenv("POLL_INTERVAL")); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil || d <= 0 {
			return Config{}, fmt.Errorf("invalid POLL_INTERVAL %q", raw)
		}
		cfg.PollInterval = d
	}

	if cfg.RPCURL == "" {
		return Config{}, fmt.Errorf("RPC_URL must not be empty")
	}
	return cfg, nil
}

// getEnv 读取字符串环境变量；为空或仅含空白时返回默认值。
// getEnv reads a string environment variable, returning fallback if unset or blank.
func getEnv(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

// getUintEnv 读取无符号整数环境变量；为空时返回默认值，格式非法时返回错误。
// getUintEnv reads an unsigned integer environment variable, returning fallback if unset or an error if invalid.
func getUintEnv(key string, fallback uint64) (uint64, error) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback, nil
	}
	v, err := strconv.ParseUint(raw, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid %s=%q: %w", key, raw, err)
	}
	return v, nil
}
