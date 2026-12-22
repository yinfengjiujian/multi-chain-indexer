package logging

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// TestNewAndRedactURL 验证 JSON/Text 日志创建、非法参数拒绝以及凭据脱敏。
// TestNewAndRedactURL verifies JSON/text logger creation, invalid options, and credential redaction.
func TestNewAndRedactURL(t *testing.T) {
	var buf bytes.Buffer
	logger, err := NewWithWriter(&buf, "info", "json")
	if err != nil {
		t.Fatalf("NewWithWriter failed: %v", err)
	}
	logger.Info("hello", "rpc", RedactURL("https://eth-sepolia.g.alchemy.com/v2/secret_key?foo=bar"))

	var parsed map[string]any
	if err := json.Unmarshal(buf.Bytes(), &parsed); err != nil {
		t.Fatalf("expected valid json log, got %q err=%v", buf.String(), err)
	}
	if strings.Contains(buf.String(), "secret_key") || strings.Contains(buf.String(), "foo=bar") {
		t.Fatalf("secret leaked in log: %s", buf.String())
	}

	dsn := RedactURL("postgres://admin:supersecret@db.internal:5432/indexer?sslmode=disable")
	if strings.Contains(dsn, "supersecret") || strings.Contains(dsn, "admin") || dsn != "postgres://db.internal:5432/***" {
		t.Fatalf("unexpected redacted DSN: %q", dsn)
	}

	if _, err := NewWithWriter(&buf, "trace", "text"); err == nil {
		t.Fatal("expected error for invalid level")
	}
	if _, err := NewWithWriter(&buf, "info", "xml"); err == nil {
		t.Fatal("expected error for invalid format")
	}
}
