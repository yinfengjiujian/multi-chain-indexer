package api

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/yinfengjiujian/multi-chain-indexer/internal/api/middleware"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/ports"
)

// NetworkTarget 描述 API 层可按 ?network= 切换查询的单条链网络目标。
// NetworkTarget identifies a chain network queryable through the API via ?network=.
type NetworkTarget struct {
	Network        string
	ChainNetworkID uint64
	Adapter        ports.ChainAdapter
}

// transferDTO 是对外 JSON 序列化的转账记录视图，金额统一用十进制字符串避免精度丢失。
// transferDTO is the JSON response shape for a decoded transfer, encoding amounts as decimal strings.
type transferDTO struct {
	ID             int64  `json:"id"`
	TaskKey        string `json:"taskKey"`
	BlockHeight    uint64 `json:"blockHeight"`
	TxHash         string `json:"txHash"`
	EventIndex     string `json:"eventIndex"`
	TokenAddress   string `json:"tokenAddress"`
	TokenSymbol    string `json:"tokenSymbol,omitempty"`
	TokenDecimals  int    `json:"tokenDecimals,omitempty"`
	FromAddress    string `json:"fromAddress"`
	ToAddress      string `json:"toAddress"`
	AmountRaw      string `json:"amountRaw"`
	TransferType   string `json:"transferType"`
	DecoderName    string `json:"decoderName"`
	DecoderVersion string `json:"decoderVersion"`
}

// Server 提供基于标准库 net/http 的多链索引查询、状态与监控指标 API。
// Server provides the multi-chain query, status, and metrics HTTP API using only stdlib net/http.
type Server struct {
	store          ports.QueryStore
	admin          ports.AdminStore
	adapter        ports.ChainAdapter
	auth           *AuthManager
	logger         *slog.Logger
	chainNetworkID uint64
	networks       []NetworkTarget
	networkByKey   map[string]NetworkTarget
	mux            *http.ServeMux
}

// NewServer 创建并注册 /healthz、/api/v1/chains、/api/v1/status、/api/v1/tasks 与 /api/v1/transfers 路由。
// NewServer creates a Server and registers health, chains, status, tasks, and transfers routes.
func NewServer(store ports.QueryStore, adapter ports.ChainAdapter, chainNetworkID uint64) *Server {
	s := &Server{
		store:          store,
		adapter:        adapter,
		chainNetworkID: chainNetworkID,
		networkByKey:   make(map[string]NetworkTarget),
		mux:            http.NewServeMux(),
	}
	defaultName := ""
	if adapter != nil {
		defaultName = adapter.Network()
	}
	// 若传入的 store 同时实现 ports.AdminStore，自动启用管理后台 CRUD 路由。
	// Automatically wire AdminStore when the backing store implements ports.AdminStore.
	if admin, ok := store.(ports.AdminStore); ok {
		s.admin = admin
	}
	s.WithNetworks(NetworkTarget{Network: defaultName, ChainNetworkID: chainNetworkID, Adapter: adapter})
	s.mux.HandleFunc("GET /healthz", s.handleHealth)
	s.mux.HandleFunc("POST /api/v1/auth/login", s.handleLogin)
	s.mux.HandleFunc("GET /api/v1/auth/me", s.requireAuth(s.handleMe))
	s.mux.HandleFunc("GET /api/v1/chains", s.requireAuth(s.handleChains))
	s.mux.HandleFunc("GET /api/v1/status", s.requireAuth(s.handleStatus))
	s.mux.HandleFunc("GET /api/v1/tasks", s.requireAuth(s.handleTasks))
	s.mux.HandleFunc("GET /api/v1/transfers", s.requireAuth(s.handleTransfers))
	s.registerAdminRoutes()
	return s
}

// WithNetworks 注册多条可按 ?network= 切换查询的链网络；列表第一条为默认网络。
// WithNetworks registers multiple chain networks selectable via ?network=; the first entry is the default.
func (s *Server) WithNetworks(targets ...NetworkTarget) *Server {
	if len(targets) == 0 {
		return s
	}
	s.networks = append([]NetworkTarget(nil), targets...)
	s.networkByKey = make(map[string]NetworkTarget, len(targets))
	for _, t := range targets {
		if t.Network != "" {
			s.networkByKey[t.Network] = t
		}
	}
	s.chainNetworkID = targets[0].ChainNetworkID
	s.adapter = targets[0].Adapter
	return s
}

// WithLogger 启用结构化 HTTP 请求日志中间件（不记录 query 参数）。
// WithLogger enables the structured HTTP request logging middleware (omitting query strings).
func (s *Server) WithLogger(logger *slog.Logger) *Server {
	s.logger = logger
	return s
}

// WithAuth 启用后台管理登录鉴权（保护 /api/v1/* 接口，/healthz 与 /metrics 保持开放）。
// WithAuth enables bearer-token authentication for /api/v1/* routes while keeping /healthz and /metrics open.
func (s *Server) WithAuth(auth *AuthManager) *Server {
	s.auth = auth
	return s
}

// WithMetrics 在当前 Server 上注册 GET /metrics 路由，并返回自身便于链式调用。
// WithMetrics registers GET /metrics on the Server using the provided Prometheus-format handler.
func (s *Server) WithMetrics(h http.Handler) *Server {
	if h != nil {
		s.mux.Handle("GET /metrics", h)
	}
	return s
}

// Handler 返回可用于 http.Server 或 httptest 的根 Handler（启用日志时自动挂载中间件）。
// Handler returns the root http.Handler, wrapping the mux with RequestLogger when configured.
func (s *Server) Handler() http.Handler {
	if s.logger != nil {
		return middleware.RequestLogger(s.logger, s.mux)
	}
	return s.mux
}

// NewHTTPServer 构造带安全超时设置的 *http.Server。
// NewHTTPServer constructs an *http.Server with safe timeout settings.
func (s *Server) NewHTTPServer(addr string, readTimeout, writeTimeout time.Duration) *http.Server {
	if readTimeout <= 0 {
		readTimeout = 10 * time.Second
	}
	if writeTimeout <= 0 {
		writeTimeout = 15 * time.Second
	}
	return &http.Server{
		Addr:              addr,
		Handler:           s.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       readTimeout,
		WriteTimeout:      writeTimeout,
		IdleTimeout:       60 * time.Second,
	}
}

// resolveNetwork 根据可选 ?network= 参数选择目标链网络；未知网络返回 ok=false。
// resolveNetwork selects the target network from ?network=, falling back to the default entry.
func (s *Server) resolveNetwork(r *http.Request) (NetworkTarget, bool) {
	key := strings.TrimSpace(r.URL.Query().Get("network"))
	if key == "" {
		return NetworkTarget{
			Network:        s.defaultNetworkName(),
			ChainNetworkID: s.chainNetworkID,
			Adapter:        s.adapter,
		}, true
	}
	target, ok := s.networkByKey[key]
	return target, ok
}

// defaultNetworkName 返回默认链网络名称。
// defaultNetworkName returns the primary registered network name.
func (s *Server) defaultNetworkName() string {
	if len(s.networks) > 0 && s.networks[0].Network != "" {
		return s.networks[0].Network
	}
	if s.adapter != nil {
		return s.adapter.Network()
	}
	return ""
}

// handleChains 处理 GET /api/v1/chains，列出当前 API 注册的全部链网络。
// handleChains handles GET /api/v1/chains, returning all registered chain networks.
func (s *Server) handleChains(w http.ResponseWriter, _ *http.Request) {
	type chainDTO struct {
		ChainNetworkID uint64 `json:"chainNetworkId"`
		Network        string `json:"network"`
		IsDefault      bool   `json:"isDefault"`
	}
	items := make([]chainDTO, 0, len(s.networks))
	for i, n := range s.networks {
		items = append(items, chainDTO{
			ChainNetworkID: n.ChainNetworkID,
			Network:        n.Network,
			IsDefault:      i == 0,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "count": len(items)})
}

// handleHealth 处理 GET /healthz 存活检查请求。
// handleHealth handles GET /healthz liveness probes.
func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// handleStatus 处理 GET /api/v1/status，返回当前网络游标高度、哈希与可选链头延迟。
// handleStatus handles GET /api/v1/status, returning cursor tip height/hash and optional chain-head lag.
func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	target, ok := s.resolveNetwork(r)
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unknown network"})
		return
	}
	ctx := r.Context()
	height, hash, found, err := s.store.GetNetworkCursor(ctx, target.ChainNetworkID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal error"})
		return
	}
	resp := map[string]any{
		"chainNetworkId": target.ChainNetworkID,
		"synced":         found,
		"lastBlock":      height,
		"lastHash":       hash,
	}
	if target.Network != "" {
		resp["network"] = target.Network
	}
	if target.Adapter != nil {
		if latest, err := target.Adapter.LatestHeight(ctx); err == nil {
			resp["chainHead"] = latest
			if found && latest >= height {
				resp["lag"] = latest - height
			}
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// handleTasks 处理 GET /api/v1/tasks，返回当前网络的任务清单、游标高度与累计 Reorg 次数。
// handleTasks handles GET /api/v1/tasks, returning tasks alongside cursor tips and reorg counts.
func (s *Server) handleTasks(w http.ResponseWriter, r *http.Request) {
	target, ok := s.resolveNetwork(r)
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unknown network"})
		return
	}
	items, err := s.store.ListTaskOverviews(r.Context(), target.ChainNetworkID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal error"})
		return
	}
	if items == nil {
		items = []model.TaskOverview{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items": items,
		"count": len(items),
	})
}

// handleTransfers 处理 GET /api/v1/transfers，支持 Keyset 游标分页（cursor_block / cursor_id）。
// handleTransfers handles GET /api/v1/transfers with keyset cursor pagination (cursor_block / cursor_id).
func (s *Server) handleTransfers(w http.ResponseWriter, r *http.Request) {
	target, ok := s.resolveNetwork(r)
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unknown network"})
		return
	}
	q := r.URL.Query()
	filter := model.DecodedTransferFilter{
		ChainNetworkID: target.ChainNetworkID,
		TaskKey:        strings.TrimSpace(q.Get("task_key")),
		Address:        normalizeQueryAddr(q.Get("address")),
		TokenAddress:   normalizeQueryAddr(q.Get("token")),
		Limit:          parseIntDefault(q.Get("limit"), 50),
	}

	// 解析可选 Keyset 分页游标（cursor_block + cursor_id）；相比 OFFSET 深翻页性能稳定且不漏/不重。
	// Parse optional keyset cursor (cursor_block + cursor_id) for stable O(log N) pagination.
	rawBlock := strings.TrimSpace(q.Get("cursor_block"))
	rawID := strings.TrimSpace(q.Get("cursor_id"))
	if rawBlock != "" || rawID != "" {
		cb, errB := strconv.ParseUint(rawBlock, 10, 64)
		cid, errI := strconv.ParseInt(rawID, 10, 64)
		if errB != nil || errI != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid keyset cursor"})
			return
		}
		filter.HasCursor = true
		filter.CursorBlock = cb
		filter.CursorID = cid
	}

	// 调用只读 QueryStore 接口查询数据（API 层不直接碰 PostgreSQL 或 RPC 拉块）。
	// Query via the read-only QueryStore interface to keep API decoupled from DB specifics.
	rows, err := s.store.ListDecodedTransfers(r.Context(), filter)
	if err != nil {
		// 对外隐藏内部错误细节，避免泄露 SQL 或表结构。
		// Hide internal error details from HTTP clients.
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal error"})
		return
	}

	// 转换为对外 DTO，并将 *big.Int 金额转成十进制字符串防止前端 JS Number 丢失精度。
	// Map rows to DTOs, formatting *big.Int amounts as decimal strings to avoid JS precision loss.
	items := make([]transferDTO, 0, len(rows))
	for _, row := range rows {
		amountRaw := "0"
		if row.Transfer.Amount != nil {
			amountRaw = row.Transfer.Amount.String()
		}
		items = append(items, transferDTO{
			ID:             row.ID,
			TaskKey:        row.TaskKey,
			BlockHeight:    row.Transfer.BlockHeight,
			TxHash:         row.Transfer.TxHash,
			EventIndex:     row.Transfer.EventIndex,
			TokenAddress:   row.Transfer.TokenAddress,
			TokenSymbol:    row.Transfer.TokenSymbol,
			TokenDecimals:  row.Transfer.TokenDecimals,
			FromAddress:    row.Transfer.FromAddress,
			ToAddress:      row.Transfer.ToAddress,
			AmountRaw:      amountRaw,
			TransferType:   string(row.Transfer.TransferType),
			DecoderName:    row.Transfer.DecoderName,
			DecoderVersion: row.Transfer.DecoderVersion,
		})
	}

	resp := map[string]any{
		"items": items,
		"count": len(items),
	}
	if len(rows) > 0 {
		last := rows[len(rows)-1]
		resp["nextCursorBlock"] = last.Transfer.BlockHeight
		resp["nextCursorId"] = last.ID
	}
	writeJSON(w, http.StatusOK, resp)
}

// normalizeQueryAddr 仅对 0x 前缀 EVM 地址转小写，保留 Base58（TRON/Solana）大小写敏感性。
// normalizeQueryAddr lowercases 0x-prefixed EVM addresses while preserving Base58 case sensitivity.
func normalizeQueryAddr(raw string) string {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, "0x") || strings.HasPrefix(s, "0X") {
		return strings.ToLower(s)
	}
	return s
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
