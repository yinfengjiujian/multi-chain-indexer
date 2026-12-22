package metrics

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestRegistryExposition 验证 Gauge/Counter 输出格式符合 Prometheus 文本规范。
// TestRegistryExposition verifies Prometheus text format output for gauges and counters.
func TestRegistryExposition(t *testing.T) {
	reg := NewRegistry()
	reg.SetGauge("indexer_last_block", 12345)
	reg.AddCounter("indexer_events_total", 10)
	reg.AddCounter("indexer_events_total", 5)

	rec := httptest.NewRecorder()
	reg.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "# TYPE indexer_last_block gauge\nindexer_last_block 12345\n") {
		t.Fatalf("missing gauge in body: %s", body)
	}
	if !strings.Contains(body, "# TYPE indexer_events_total counter\nindexer_events_total 15\n") {
		t.Fatalf("missing counter in body: %s", body)
	}
}
