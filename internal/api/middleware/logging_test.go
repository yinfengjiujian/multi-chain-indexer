package middleware

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestRequestLogger 验证状态码捕获、结构化字段输出与 query 参数脱敏（不落日志）。
// TestRequestLogger verifies status capture, structured fields, and omission of query strings.
func TestRequestLogger(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))

	inner := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
	})
	h := RequestLogger(logger, inner)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/test?secret=topsecret", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d", rec.Code)
	}
	if strings.Contains(buf.String(), "topsecret") {
		t.Fatalf("query string leaked into request log: %s", buf.String())
	}

	var entry map[string]any
	if err := json.Unmarshal(buf.Bytes(), &entry); err != nil {
		t.Fatalf("invalid json log: %v raw=%s", err, buf.String())
	}
	if entry["method"] != "POST" || entry["path"] != "/api/v1/test" || entry["status"] != float64(http.StatusCreated) {
		t.Fatalf("unexpected log entry: %+v", entry)
	}
}
