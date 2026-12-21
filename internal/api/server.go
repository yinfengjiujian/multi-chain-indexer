package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/ports"
)

// Server 提供索引器查询与健康检查 HTTP API（纯标准库 net/http，零多余依赖）。
// Server provides the indexer query and health-check HTTP API using only the standard library net/http package.
type Server struct {
	store      ports.Store
	chain      ports.ChainClient
	cursorName string
	mux        *http.ServeMux
}

// NewServer 创建并注册路由。
// NewServer creates a Server and registers its HTTP routes.
func NewServer(store ports.Store, chain ports.ChainClient, cursorName string) *Server {
	s := &Server{
		store:      store,
		chain:      chain,
		cursorName: cursorName,
		mux:        http.NewServeMux(),
	}
	s.mux.HandleFunc("GET /healthz", s.handleHealth)
	s.mux.HandleFunc("GET /status", s.handleStatus)
	s.mux.HandleFunc("GET /transfers", s.handleTransfers)
	s.mux.HandleFunc("GET /address/{address}/transfers", s.handleAddressTransfers)
	return s
}

// Handler 返回可用于 http.Server 或 httptest 的根 Handler。
// Handler returns the root http.Handler for use with http.Server or httptest.
func (s *Server) Handler() http.Handler {
	return s.mux
}

// NewHTTPServer 构造带安全超时设置的 *http.Server。
// NewHTTPServer constructs an *http.Server with safe timeout settings.
func (s *Server) NewHTTPServer(addr string) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           s.mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
}

// handleHealth 处理 GET /healthz 健康检查请求。
// handleHealth handles GET /healthz health-check requests.
func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// handleStatus 处理 GET /status，返回游标进度、已索引统计以及可选的链头延迟。
// handleStatus handles GET /status, returning cursor progress, indexed counts, and optional chain-head lag.
func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	cursor, err := s.store.GetCursor(ctx, s.cursorName)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	blocks, transfers, err := s.store.Stats(ctx)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	resp := map[string]any{
		"cursor":    cursor,
		"blocks":    blocks,
		"transfers": transfers,
	}
	if s.chain != nil {
		if latest, err := s.chain.LatestBlockNumber(ctx); err == nil {
			resp["chainHead"] = latest
			if cursor != nil && latest >= cursor.LastBlock {
				resp["lag"] = latest - cursor.LastBlock
			}
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// handleTransfers 处理 GET /transfers，按 address、token、limit、offset 筛选分页查询转账记录。
// handleTransfers handles GET /transfers with address, token, limit, and offset query filters.
func (s *Server) handleTransfers(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	filter := model.TransferFilter{
		Address: strings.ToLower(strings.TrimSpace(q.Get("address"))),
		Token:   strings.ToLower(strings.TrimSpace(q.Get("token"))),
		Limit:   parseIntDefault(q.Get("limit"), 50),
		Offset:  parseIntDefault(q.Get("offset"), 0),
	}
	items, err := s.store.ListTransfers(r.Context(), filter)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items": items,
		"count": len(items),
	})
}

// handleAddressTransfers 处理 GET /address/{address}/transfers，校验地址格式后返回相关转账记录。
// handleAddressTransfers handles GET /address/{address}/transfers, validating the address before returning matching transfers.
func (s *Server) handleAddressTransfers(w http.ResponseWriter, r *http.Request) {
	addr := strings.ToLower(strings.TrimSpace(r.PathValue("address")))
	if !strings.HasPrefix(addr, "0x") || len(addr) != 42 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid ethereum address"})
		return
	}
	q := r.URL.Query()
	filter := model.TransferFilter{
		Address: addr,
		Token:   strings.ToLower(strings.TrimSpace(q.Get("token"))),
		Limit:   parseIntDefault(q.Get("limit"), 50),
		Offset:  parseIntDefault(q.Get("offset"), 0),
	}
	items, err := s.store.ListTransfers(r.Context(), filter)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"address": addr,
		"items":   items,
		"count":   len(items),
	})
}

// parseIntDefault 解析整数字符串；为空或解析失败时返回默认值。
// parseIntDefault parses an integer string, returning fallback if empty or invalid.
func parseIntDefault(raw string, fallback int) int {
	if raw == "" {
		return fallback
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return fallback
	}
	return v
}

// writeJSON 以 UTF-8 JSON 格式写入响应状态码与数据。
// writeJSON writes a UTF-8 JSON response with the given HTTP status code.
func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
