package webhook

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// TestDispatcherSignatureRetryAndCancel 验证 HMAC 签名、500→200 自动重试、400 快速失败与 ctx 取消。
// TestDispatcherSignatureRetryAndCancel verifies HMAC signing, 500->200 retries, 400 fail-fast, and ctx cancellation.
func TestDispatcherSignatureRetryAndCancel(t *testing.T) {
	secret := []byte("top-secret-key")
	payload := []byte(`{"event":"transfer","amount":"100"}`)
	wantSig := ComputeSignature(secret, payload)

	var attempts atomic.Int32
	var gotSig atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if string(body) == string(payload) {
			gotSig.Store(r.Header.Get(SignatureHeader))
		}
		switch r.URL.Path {
		case "/flaky":
			if attempts.Add(1) < 3 {
				http.Error(w, "temporary error", http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusOK)
		case "/bad":
			attempts.Add(1)
			http.Error(w, "bad request", http.StatusBadRequest)
		case "/always500":
			attempts.Add(1)
			http.Error(w, "down", http.StatusInternalServerError)
		}
	}))
	defer srv.Close()

	d := NewDispatcher(srv.Client(), RetryConfig{
		MaxRetries: 3,
		BaseDelay:  2 * time.Millisecond,
		MaxDelay:   10 * time.Millisecond,
	})

	// 1) 500 -> 500 -> 200 重试成功且 HMAC 签名头完全匹配。
	// 1) Retries on 500 until 200 OK with exact HMAC-SHA256 signature header.
	attempts.Store(0)
	res := d.Dispatch(context.Background(), Target{URL: srv.URL + "/flaky", Secret: secret, EventID: "evt-1"}, payload)
	if res.Err != nil || res.StatusCode != http.StatusOK || res.Attempts != 3 {
		t.Fatalf("expected success on attempt 3, got %+v", res)
	}
	if sig, _ := gotSig.Load().(string); sig != wantSig {
		t.Fatalf("signature mismatch: want=%s got=%s", wantSig, sig)
	}

	// 2) 400 客户端错误不重试，立即返回。
	// 2) HTTP 400 must fail immediately without retrying.
	attempts.Store(0)
	resBad := d.Dispatch(context.Background(), Target{URL: srv.URL + "/bad", Secret: secret}, payload)
	if resBad.Err == nil || resBad.StatusCode != http.StatusBadRequest || resBad.Attempts != 1 {
		t.Fatalf("expected immediate failure on 400, got %+v", resBad)
	}

	// 3) 退避期间 ctx 被取消时应立即退出。
	// 3) Canceling ctx during backoff must abort promptly.
	attempts.Store(0)
	slow := NewDispatcher(srv.Client(), RetryConfig{
		MaxRetries: 5,
		BaseDelay:  200 * time.Millisecond,
		MaxDelay:   time.Second,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	resCancel := slow.Dispatch(ctx, Target{URL: srv.URL + "/always500", Secret: secret}, payload)
	if resCancel.Err == nil || resCancel.Attempts != 1 {
		t.Fatalf("expected ctx cancellation after 1 attempt, got %+v", resCancel)
	}
}
