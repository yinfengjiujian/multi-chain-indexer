package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/storage/memory"
)

// TestAdminEndpointsCRUD 验证监听地址、Webhook 端点/投递重试与死信队列管理接口闭环。
// TestAdminEndpointsCRUD verifies watched addresses, webhooks, delivery retry, and DLQ triage routes.
func TestAdminEndpointsCRUD(t *testing.T) {
	ctx := context.Background()
	mem := memory.NewIngestMemoryStore()
	netID, err := mem.EnsureNetwork(ctx, model.NetworkIdentity{
		ChainType: model.ChainTypeEVM, Network: "ethereum-sepolia", NativeChainID: "11155111",
	})
	if err != nil {
		t.Fatal(err)
	}
	mem.SeedAdminRecords(
		[]model.WebhookDelivery{{
			ID: 101, EndpointID: 1, EndpointName: "ops", EndpointURL: "https://example.invalid/hook",
			ChainNetworkID: netID, EventID: "evt-1", Status: "failed", AttemptCount: 5, LastError: "http 500",
		}},
		[]model.FailedEvent{{
			ID: 201, ChainNetworkID: netID, TaskKey: "erc20_all", BlockNumber: 123,
			TxHash: "0xbad", EventIndex: "0", DecoderName: "erc20_transfer", DecoderVersion: "v1",
			ErrorMessage: "malformed log", Status: "open",
		}},
	)
	srv := NewServer(mem, nil, netID).Handler()

	// 1. Watched Address CRUD
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/watched-addresses",
		bytes.NewBufferString(`{"address":"0xAbC","label":"treasury"}`)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create watched addr code=%d body=%s", rec.Code, rec.Body.String())
	}
	var wa model.WatchedAddress
	_ = json.Unmarshal(rec.Body.Bytes(), &wa)
	if wa.Address != "0xabc" || !wa.Enabled {
		t.Fatalf("unexpected watched address: %+v", wa)
	}

	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodPatch, fmt.Sprintf("/api/v1/watched-addresses/%d", wa.ID),
		bytes.NewBufferString(`{"enabled":false,"label":"paused"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("patch watched addr code=%d body=%s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/api/v1/watched-addresses/%d", wa.ID), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("delete watched addr code=%d", rec.Code)
	}

	// 2. Webhook Endpoint validation + CRUD
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/webhooks",
		bytes.NewBufferString(`{"name":"bad","url":"ftp://invalid"}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on ftp webhook url, got %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/webhooks",
		bytes.NewBufferString(`{"name":"ops","url":"https://example.invalid/hook","secretEnvKey":"WH_SECRET","events":["transfer"]}`)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create webhook code=%d body=%s", rec.Code, rec.Body.String())
	}
	var ep model.WebhookEndpoint
	_ = json.Unmarshal(rec.Body.Bytes(), &ep)

	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/webhooks", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("list webhooks code=%d", rec.Code)
	}

	// 3. Delivery retry resets failed -> pending
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/webhook-deliveries/101/retry", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("retry delivery code=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/webhook-deliveries?status=pending", nil))
	var dels struct {
		Count int `json:"count"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &dels)
	if dels.Count != 1 {
		t.Fatalf("expected 1 pending delivery after retry, got %d", dels.Count)
	}

	// 4. Failed event status update
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/failed-events/201/status",
		bytes.NewBufferString(`{"status":"ignored"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("update failed event status code=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/failed-events/201/status",
		bytes.NewBufferString(`{"status":"bogus"}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid DLQ status, got %d", rec.Code)
	}
}
