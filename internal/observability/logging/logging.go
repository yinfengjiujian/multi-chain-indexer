package logging

import (
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"strings"
)

// New 根据级别与格式（text 或 json）构造结构化 slog.Logger。
// New constructs a structured slog.Logger for the configured verbosity level and format (text or json).
func New(level, format string) (*slog.Logger, error) {
	return NewWithWriter(os.Stdout, level, format)
}

// NewWithWriter 允许指定输出目标（方便单测捕获日志输出）。
// NewWithWriter creates a logger writing to w, useful for unit testing log output.
func NewWithWriter(w io.Writer, level, format string) (*slog.Logger, error) {
	lvl, err := parseLevel(level)
	if err != nil {
		return nil, err
	}
	opts := &slog.HandlerOptions{Level: lvl}

	switch strings.ToLower(strings.TrimSpace(format)) {
	case "", "text":
		return slog.New(slog.NewTextHandler(w, opts)), nil
	case "json":
		return slog.New(slog.NewJSONHandler(w, opts)), nil
	default:
		return nil, fmt.Errorf("invalid log format %q (must be text or json)", format)
	}
}

// RedactURL 对 RPC URL 或数据库 DSN 脱敏，仅保留协议与主机名，防止 API Key 与密码泄露。
// RedactURL masks credentials, paths, and query parameters from URLs/DSNs, keeping only scheme and host.
func RedactURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme == "" {
		return "<redacted>"
	}
	return u.Scheme + "://" + u.Host + "/***"
}

// parseLevel 解析日志级别字符串为 slog.Level。
// parseLevel parses a log level string into slog.Level.
func parseLevel(raw string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "info":
		return slog.LevelInfo, nil
	case "debug":
		return slog.LevelDebug, nil
	case "warn":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return 0, fmt.Errorf("invalid log level %q", raw)
	}
}
