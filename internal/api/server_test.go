package api

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/observability/metrics"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/storage/memory"
)

// TestAPIEndpoints 验证 /healthz、/metrics、/api/v1/status 与 /api/v1/transfers Keyset 分页接口。
// TestAPIEndpoints verifies /healthz, /metrics, /api/v1/status, and /api/v1/transfers keyset pagination.
func TestAPIEndpoints(t *testing.T) {
	ctx := context.Background()
	mem := memory.NewIngestMemoryStore()
	netID, err := mem.EnsureNetwork(ctx, model.NetworkIdentity{
		ChainType: model.ChainTypeEVM, Network: "ethereum-sepolia", NativeChainID: "11155111",
	})
	if err != nil {
		t.Fatal(err)
	}

	alice := "0x1111111111111111111111111111111111111111"
	bob := "0x2222222222222222222222222222222222222222"
	tok := "0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

	if err := mem.SyncTasks(ctx, netID, []model.TaskSpec{
		{TaskKey: "erc20_all", DecoderName: "erc20_transfer", DecoderVersion: "v1", ScopeName: "full", Enabled: true},
	}); err != nil {
		t.Fatal(err)
	}

	if err := mem.SaveIngestBatch(ctx, netID, []model.RawBlock{
		{ChainNetworkID: netID, Height: 10, Hash: "0xh10", ParentHash: "0xh9", Timestamp: 1000},
		{ChainNetworkID: netID, Height: 11, Hash: "0xh11", ParentHash: "0xh10", Timestamp: 1012},
	}, []model.TaskCommit{
		{
			TaskKey: "erc20_all", LastBlock: 11, LastHash: "0xh11",
			Records: []model.DecodedRecord{
				{Kind: "erc20_transfer", Transfer: &model.DecodedTransfer{
					ChainNetworkID: netID, BlockHeight: 10, TxHash: "0xt1", EventIndex: "0",
					TokenAddress: tok, FromAddress: alice, ToAddress: bob, Amount: big.NewInt(500),
					TransferType: model.TransferTypeToken, DecoderName: "erc20_transfer", DecoderVersion: "v1",
				}},
				{Kind: "erc20_transfer", Transfer: &model.DecodedTransfer{
					ChainNetworkID: netID, BlockHeight: 11, TxHash: "0xt2", EventIndex: "0",
					TokenAddress: tok, FromAddress: bob, ToAddress: alice, Amount: big.NewInt(200),
					TransferType: model.TransferTypeToken, DecoderName: "erc20_transfer", DecoderVersion: "v1",
				}},
			},
		},
	}); err != nil {
		t.Fatal(err)
	}

	reg := metrics.NewRegistry()
	reg.SetGauge("indexer_up", 1)
	srv := NewServer(mem, nil, netID).WithMetrics(reg.Handler()).Handler()

	// 回填再次命中已有流水时，筛选结果保留首次来源并展示两个任务。
	// Backfill matching an existing row preserves the first writer and exposes both memberships.
	n, err := mem.SaveBackfillBatch(ctx, netID, nil, []model.TaskCommit{{TaskKey: "history", Records: []model.DecodedRecord{
		{Transfer: &model.DecodedTransfer{ChainNetworkID: netID, BlockHeight: 10, TxHash: "0xt1", EventIndex: "0"}},
	}}})
	if err != nil || n != 0 {
		t.Fatalf("repeat backfill inserted %d: %v", n, err)
	}
	hit := httptest.NewRecorder()
	srv.ServeHTTP(hit, httptest.NewRequest(http.MethodGet, "/api/v1/transfers?task_key=history", nil))
	var filtered struct{ Items []transferDTO }
	if err := json.Unmarshal(hit.Body.Bytes(), &filtered); err != nil || len(filtered.Items) != 1 {
		t.Fatalf("unexpected filtered response: %s (%v)", hit.Body.String(), err)
	}
	if row := filtered.Items[0]; row.TxHash != "0xt1" || row.TaskKey != "erc20_all" ||
		len(row.TaskKeys) != 2 || row.TaskKeys[0] != "erc20_all" || row.TaskKeys[1] != "history" {
		t.Fatalf("unexpected task membership: %+v", row)
	}

	// /healthz
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("healthz code=%d", rec.Code)
	}

	// /metrics
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK || len(rec.Body.Bytes()) == 0 {
		t.Fatalf("metrics code=%d", rec.Code)
	}

	// /api/v1/status
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/status", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status code=%d", rec.Code)
	}
	var statusResp struct {
		Synced    bool   `json:"synced"`
		LastBlock uint64 `json:"lastBlock"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &statusResp); err != nil {
		t.Fatal(err)
	}
	if !statusResp.Synced || statusResp.LastBlock != 11 {
		t.Fatalf("unexpected status: %+v", statusResp)
	}

	// /api/v1/tasks
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/tasks", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("tasks code=%d body=%s", rec.Code, rec.Body.String())
	}
	var tasksResp struct {
		Count int                  `json:"count"`
		Items []model.TaskOverview `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &tasksResp); err != nil {
		t.Fatal(err)
	}
	if tasksResp.Count != 1 || tasksResp.Items[0].TaskKey != "erc20_all" || tasksResp.Items[0].LastScannedHeight != 11 {
		t.Fatalf("unexpected tasks response: %+v", tasksResp)
	}

	// /api/v1/transfers 第一页（limit=1）
	// /api/v1/transfers page 1 (limit=1)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/transfers?limit=1", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("transfers page1 code=%d body=%s", rec.Code, rec.Body.String())
	}
	var page1 struct {
		Count           int           `json:"count"`
		NextCursorBlock uint64        `json:"nextCursorBlock"`
		NextCursorID    int64         `json:"nextCursorId"`
		Items           []transferDTO `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page1); err != nil {
		t.Fatal(err)
	}
	if page1.Count != 1 || page1.Items[0].TxHash != "0xt2" {
		t.Fatalf("unexpected page1: %+v", page1)
	}

	// /api/v1/transfers 第二页（Keyset 游标）
	// /api/v1/transfers page 2 via keyset cursor
	url2 := fmt.Sprintf("/api/v1/transfers?limit=1&cursor_block=%d&cursor_id=%d", page1.NextCursorBlock, page1.NextCursorID)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, url2, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("transfers page2 code=%d body=%s", rec.Code, rec.Body.String())
	}
	var page2 struct {
		Count int           `json:"count"`
		Items []transferDTO `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page2); err != nil {
		t.Fatal(err)
	}
	if page2.Count != 1 || page2.Items[0].TxHash != "0xt1" {
		t.Fatalf("unexpected page2: %+v", page2)
	}

	// 非法游标应返回 400
	// Invalid cursor returns 400
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/transfers?cursor_block=bad&cursor_id=1", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid cursor, got %d", rec.Code)
	}

	// 验证多链注册与 ?network= 切换及未知网络返回 400。
	// Verify /api/v1/chains, ?network= switching, and 400 on unknown network.
	netID2, err := mem.EnsureNetwork(ctx, model.NetworkIdentity{
		ChainType: model.ChainTypeEVM, Network: "base-sepolia", NativeChainID: "84532",
	})
	if err != nil {
		t.Fatal(err)
	}
	multiSrv := NewServer(mem, nil, netID).WithNetworks(
		NetworkTarget{Network: "ethereum-sepolia", ChainNetworkID: netID},
		NetworkTarget{Network: "base-sepolia", ChainNetworkID: netID2},
	).Handler()

	rec = httptest.NewRecorder()
	multiSrv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/chains", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("chains code=%d", rec.Code)
	}
	var chainsResp struct {
		Count int `json:"count"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &chainsResp); err != nil || chainsResp.Count != 2 {
		t.Fatalf("expected 2 chains, got %+v err=%v", chainsResp, err)
	}

	rec = httptest.NewRecorder()
	multiSrv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/status?network=base-sepolia", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("base-sepolia status code=%d", rec.Code)
	}
	var baseStatus struct {
		ChainNetworkID uint64 `json:"chainNetworkId"`
		Synced         bool   `json:"synced"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &baseStatus); err != nil || baseStatus.ChainNetworkID != netID2 || baseStatus.Synced {
		t.Fatalf("unexpected base status: %+v err=%v", baseStatus, err)
	}

	rec = httptest.NewRecorder()
	multiSrv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/status?network=unknown", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for unknown network, got %d", rec.Code)
	}
}
