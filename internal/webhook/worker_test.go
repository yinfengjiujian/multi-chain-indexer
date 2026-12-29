package webhook

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// fakeDeliveryStore 模拟 DB 投递队列并记录状态更新。
// fakeDeliveryStore simulates the persistent delivery queue for webhook.Worker tests.
type fakeDeliveryStore struct {
	items    []DueDelivery
	outcomes map[int64]DeliveryOutcome
}

// ListDueDeliveries 返回测试待投递记录列表。
// ListDueDeliveries returns configured due delivery rows.
func (f *fakeDeliveryStore) ListDueDeliveries(context.Context, uint64, int) ([]DueDelivery, error) {
	return f.items, nil
}

// BeginWebhookDispatch 允许发送测试队列中非作废的记录。
// BeginWebhookDispatch authorizes non-revoked fixture deliveries.
func (f *fakeDeliveryStore) BeginWebhookDispatch(_ context.Context, id int64) (bool, error) {
	return id != 4, nil
}

// MarkDeliveryResult 保存单条投递结果。
// MarkDeliveryResult records the delivery outcome for the given ID.
func (f *fakeDeliveryStore) MarkDeliveryResult(_ context.Context, id int64, outcome DeliveryOutcome) error {
	f.outcomes[id] = outcome
	return nil
}

// TestWorkerPersistentOutcomes 验证成功投递、可重试 500 退避调度与不可重试 400 终态失败。
// TestWorkerPersistentOutcomes verifies delivered, retrying (500), and terminal failed (400) DB outcomes.
func TestWorkerPersistentOutcomes(t *testing.T) {
	secret := "env-webhook-secret"
	payload := []byte(`{"id":"evt-1"}`)
	wantSig := ComputeSignature([]byte(secret), payload)
	var gotSig string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			gotSig = r.Header.Get(SignatureHeader)
			w.WriteHeader(http.StatusOK)
		case "/retry":
			w.WriteHeader(http.StatusServiceUnavailable)
		case "/fail":
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	st := &fakeDeliveryStore{
		items: []DueDelivery{
			{ID: 1, EndpointURL: srv.URL + "/ok", SecretEnvKey: "TEST_WH_SECRET", EventID: "e1", Payload: payload},
			{ID: 2, EndpointURL: srv.URL + "/retry", EventID: "e2", Payload: payload, AttemptCount: 1},
			{ID: 3, EndpointURL: srv.URL + "/fail", EventID: "e3", Payload: payload, AttemptCount: 0},
			{ID: 4, EndpointURL: srv.URL + "/ok", EventID: "revoked", Payload: payload},
		},
		outcomes: make(map[int64]DeliveryOutcome),
	}

	d := NewDispatcher(srv.Client(), RetryConfig{MaxRetries: 0})
	w := NewWorker(d, st, WorkerOptions{
		ChainNetworkID: 1,
		MaxAttempts:    4,
		BaseBackoff:    5 * time.Second,
		MaxBackoff:     time.Minute,
		SecretLookup: func(key string) string {
			if key == "TEST_WH_SECRET" {
				return secret
			}
			return ""
		},
	})

	n, err := w.RunOnce(context.Background())
	if err != nil || n != 1 {
		t.Fatalf("expected 1 delivered item, got n=%d err=%v", n, err)
	}
	if gotSig != wantSig {
		t.Fatalf("HMAC mismatch: want=%s got=%s", wantSig, gotSig)
	}
	if st.outcomes[1].Status != StatusDelivered || st.outcomes[1].AttemptCount != 1 {
		t.Fatalf("unexpected outcome for #1: %+v", st.outcomes[1])
	}
	if st.outcomes[2].Status != StatusRetrying || st.outcomes[2].AttemptCount != 2 || st.outcomes[2].NextRetryAt == nil {
		t.Fatalf("unexpected outcome for #2: %+v", st.outcomes[2])
	}
	if st.outcomes[3].Status != StatusFailed || st.outcomes[3].AttemptCount != 1 || st.outcomes[3].NextRetryAt != nil {
		t.Fatalf("unexpected outcome for #3: %+v", st.outcomes[3])
	}
}
