package client

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// TestClientRateLimitAndRetryAfter 验证最小请求间隔限速与 HTTP 429 Retry-After 退避重试。
// TestClientRateLimitAndRetryAfter verifies MinInterval pacing and HTTP 429 Retry-After retries.
func TestClientRateLimitAndRetryAfter(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		if n == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"blockID":      "0000ok",
			"block_header": map[string]any{"raw_data": map[string]any{"number": 42}},
		})
	}))
	defer srv.Close()

	cli, err := NewClient(srv.URL, Options{
		Network:     "tron-mainnet",
		MaxRetries:  2,
		BaseDelay:   10 * time.Millisecond,
		MaxDelay:    2 * time.Second,
		MinInterval: 60 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()

	start := time.Now()
	h, err := cli.LatestHeight(context.Background())
	if err != nil || h != 42 {
		t.Fatalf("expected height 42 after 429 retry, got h=%d err=%v", h, err)
	}
	if attempts.Load() != 2 {
		t.Fatalf("expected 2 attempts, got %d", attempts.Load())
	}
	if elapsed := time.Since(start); elapsed < 900*time.Millisecond {
		t.Fatalf("expected Retry-After delay ~1s, got %s", elapsed)
	}

	// 验证连续两次请求遵循 MinInterval 限速间隔。
	// Verify back-to-back calls honor MinInterval pacing.
	t0 := time.Now()
	if _, err := cli.LatestHeight(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := cli.LatestHeight(context.Background()); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(t0); elapsed < 50*time.Millisecond {
		t.Fatalf("expected MinInterval pacing >=50ms, got %s", elapsed)
	}

	// 验证 TronGrid JSON 响应体中的 "suspended for N s" 会被识别为等待 N+1 秒。
	// Verify TronGrid's JSON "suspended for N s" body hint is parsed with +1s safety margin.
	if got := cli.retryDelay("", []byte(`{"Error":"The user exceeds the frequency limit(500), and the query server is suspended for 30 s"}`), 0); got != 31*time.Second {
		t.Fatalf("expected 31s from suspended body hint, got %s", got)
	}
}
