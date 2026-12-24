package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/storage/memory"
)

// TestAuthLoginAndProtectedRoutes 验证登录签发 Token、未授权 401、篡改拒绝与合法访问 200。
// TestAuthLoginAndProtectedRoutes verifies login token issuance, 401 enforcement, tampering rejection, and authorized access.
func TestAuthLoginAndProtectedRoutes(t *testing.T) {
	ctx := context.Background()
	mem := memory.NewIngestMemoryStore()
	netID, err := mem.EnsureNetwork(ctx, model.NetworkIdentity{
		ChainType: model.ChainTypeEVM, Network: "ethereum-sepolia", NativeChainID: "11155111",
	})
	if err != nil {
		t.Fatal(err)
	}

	auth, err := NewAuthManager(AuthConfig{
		Username: "admin",
		Password: "secret",
		Secret:   "test-secret-key",
		TTL:      time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(mem, nil, netID).WithAuth(auth).Handler()

	// 未携带 Token 访问业务接口必须返回 401，但 /healthz 保持 200。
	// Unauthenticated access to /api/v1/* must return 401 while /healthz stays open.
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected /healthz 200, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/status", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected /api/v1/status 401 without token, got %d", rec.Code)
	}

	// 错误密码应返回 401。
	// Wrong password must return 401.
	badBody, _ := json.Marshal(map[string]string{"username": "admin", "password": "wrong"})
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewReader(badBody)))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for bad password, got %d", rec.Code)
	}

	// 正确账号密码应签发合法 Token。
	// Valid credentials must return a working bearer token.
	goodBody, _ := json.Marshal(map[string]string{"username": "admin", "password": "secret"})
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewReader(goodBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 login, got %d body=%s", rec.Code, rec.Body.String())
	}
	var loginResp struct {
		Token    string `json:"token"`
		Username string `json:"username"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &loginResp); err != nil {
		t.Fatal(err)
	}
	if loginResp.Token == "" || loginResp.Username != "admin" {
		t.Fatalf("unexpected login response: %+v", loginResp)
	}

	// 携带合法 Token 访问 /api/v1/auth/me 和 /api/v1/status 均应返回 200。
	// Authorized calls with the bearer token must succeed.
	for _, path := range []string{"/api/v1/auth/me", "/api/v1/status", "/api/v1/tasks", "/api/v1/transfers"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+loginResp.Token)
		rec = httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 for %s, got %d body=%s", path, rec.Code, rec.Body.String())
		}
	}

	// 篡改签名应返回 401。
	// Tampered token must be rejected with 401.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/status", nil)
	req.Header.Set("Authorization", "Bearer "+loginResp.Token+"tampered")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for tampered token, got %d", rec.Code)
	}
}
