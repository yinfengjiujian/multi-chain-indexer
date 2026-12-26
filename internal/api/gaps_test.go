package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/storage/memory"
)

// TestSyncGapEndpoints 验证 GET /api/v1/sync-gaps 与 POST /api/v1/sync-gaps/{id}/status 行为。
// TestSyncGapEndpoints verifies listing and updating sync gaps over the HTTP API.
func TestSyncGapEndpoints(t *testing.T) {
	ctx := context.Background()
	store := memory.NewIngestMemoryStore()
	netID, _ := store.EnsureNetwork(ctx, model.NetworkIdentity{ChainType: model.ChainTypeEVM, Network: "ethereum-sepolia", NativeChainID: "11155111"})
	gap, _ := store.RecordSyncGap(ctx, model.SyncGap{
		ChainNetworkID: netID,
		FromHeight:     12403123,
		ToHeight:       12403132,
		Reason:         "4444 pruned history unavailable",
	})

	srv := NewServer(store, nil, netID).WithNetworks(NetworkTarget{Network: "ethereum-sepolia", ChainNetworkID: netID})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/sync-gaps?network=ethereum-sepolia&status=open", nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/sync-gaps status=%d body=%s", rec.Code, rec.Body.String())
	}
	var listResp struct {
		Count int             `json:"count"`
		Items []model.SyncGap `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("decode list resp: %v", err)
	}
	if listResp.Count != 1 || listResp.Items[0].FromHeight != 12403123 {
		t.Fatalf("unexpected list response: %+v", listResp)
	}

	idStr := strconv.FormatInt(gap.ID, 10)
	body := bytes.NewBufferString(`{"status":"resolved","backfillJobId":12}`)
	req = httptest.NewRequest(http.MethodPost, "/api/v1/sync-gaps/"+idStr+"/status?network=ethereum-sepolia", body)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST status update=%d body=%s", rec.Code, rec.Body.String())
	}

	// 非法状态返回 400。
	// Invalid status must return HTTP 400.
	req = httptest.NewRequest(http.MethodPost, "/api/v1/sync-gaps/"+idStr+"/status?network=ethereum-sepolia", bytes.NewBufferString(`{"status":"bogus"}`))
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid status, got %d", rec.Code)
	}
}
