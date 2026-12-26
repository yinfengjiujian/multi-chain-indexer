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

// TestBackfillEndpoints 验证双模式回填任务创建、参数校验、Alchemy 门禁与取消接口。
// TestBackfillEndpoints verifies backfill job creation, validation, Alchemy gating, and cancel routes.
func TestBackfillEndpoints(t *testing.T) {
	ctx := context.Background()
	mem := memory.NewIngestMemoryStore()
	netID, err := mem.EnsureNetwork(ctx, model.NetworkIdentity{
		ChainType: model.ChainTypeEVM, Network: "ethereum-sepolia", NativeChainID: "11155111",
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1) 未配置 Alchemy 时，alchemy 任务必须返回 400 明确提示。
	// 1) Creating an alchemy job without Alchemy configured returns 400.
	srvNoAlc := NewServer(mem, nil, netID).Handler()
	rec := httptest.NewRecorder()
	srvNoAlc.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/backfill-jobs",
		bytes.NewBufferString(`{"mode":"alchemy","addresses":["0xabc"]}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when alchemy not configured, got %d body=%s", rec.Code, rec.Body.String())
	}

	// 2) 配置 Alchemy 后，两类模式都可正常创建、查询与取消。
	// 2) With Alchemy ready, both modes create, list, and cancel cleanly.
	srv := NewServer(mem, nil, netID).WithAlchemyReady(map[uint64]bool{netID: true}).Handler()

	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/backfill-jobs",
		bytes.NewBufferString(`{"mode":"rpc_range","addresses":["0xAbC"],"categories":["erc20"],"fromTime":"2026-12-01T00:00:00Z","toTime":"2026-12-02T00:00:00Z"}`)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create rpc backfill failed: code=%d body=%s", rec.Code, rec.Body.String())
	}
	var rpcJob model.BackfillJob
	_ = json.Unmarshal(rec.Body.Bytes(), &rpcJob)
	if rpcJob.Mode != model.BackfillModeRPCRange || rpcJob.Addresses[0] != "0xabc" || rpcJob.FromTime == nil {
		t.Fatalf("unexpected rpc job: %+v", rpcJob)
	}

	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/backfill-jobs",
		bytes.NewBufferString(`{"mode":"alchemy","addresses":["0xAbC"]}`)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create alchemy backfill failed: code=%d body=%s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/backfill-jobs/%d/cancel", rpcJob.ID), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("cancel backfill failed: code=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/backfill-jobs?mode=rpc_range", nil))
	var list struct {
		Count int                 `json:"count"`
		Items []model.BackfillJob `json:"items"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &list)
	if list.Count != 1 || list.Items[0].Status != model.BackfillStatusCancelled {
		t.Fatalf("unexpected rpc list: %+v", list)
	}
}
