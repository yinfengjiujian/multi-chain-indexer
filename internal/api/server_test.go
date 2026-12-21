package api

import (
	"context"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/storage/memory"
)

// TestAPIEndpoints 验证 /healthz、/status 与 /address/{address}/transfers 接口的响应。
// TestAPIEndpoints verifies responses for /healthz, /status, and /address/{address}/transfers endpoints.
func TestAPIEndpoints(t *testing.T) {
	ctx := context.Background()
	mem := memory.NewMemoryStore()
	alice := "0x1111111111111111111111111111111111111111"
	bob := "0x2222222222222222222222222222222222222222"
	tok := "0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

	if err := mem.SaveBatch(ctx, "test", []model.Block{
		{Number: 10, Hash: "0xh10", ParentHash: "0xh9", Timestamp: 1000},
	}, []model.TransferEvent{
		{BlockNumber: 10, BlockHash: "0xh10", TxHash: "0xt1", LogIndex: 0, Token: tok, From: alice, To: bob, Amount: big.NewInt(500), AmountRaw: "500"},
	}, 0); err != nil {
		t.Fatal(err)
	}

	srv := NewServer(mem, nil, "test").Handler()

	// /healthz
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("healthz code=%d", rec.Code)
	}

	// /status
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/status", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status code=%d", rec.Code)
	}
	var st struct {
		Blocks    int64 `json:"blocks"`
		Transfers int64 `json:"transfers"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if st.Blocks != 1 || st.Transfers != 1 {
		t.Fatalf("unexpected stats: %+v", st)
	}

	// 测试 /address/{addr}/transfers 非法地址
	// /address/{addr}/transfers invalid address
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/address/bad/transfers", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid address, got %d", rec.Code)
	}

	// 测试 /address/{addr}/transfers 合法地址
	// /address/{addr}/transfers valid address
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/address/"+alice+"/transfers", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("address transfers code=%d body=%s", rec.Code, rec.Body.String())
	}
	var res struct {
		Count int `json:"count"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Count != 1 {
		t.Fatalf("expected 1 transfer, got %d", res.Count)
	}
}
