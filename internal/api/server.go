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
	// 链网络名称（如 ethereum-sepolia）。
	// Chain network key (e.g., ethereum-sepolia).
	Network string
	// 数据库 chain_network.id 外键。
	// Surrogate chain_network.id.
	ChainNetworkID uint64
	// 链家族类型（evm / tron / solana），在历史只读链无 Adapter 时仍可准确返回。
	// Chain family type retained even for inactive historical networks without a live adapter.
	ChainType string
	// 可选链适配器（用于 /api/v1/status 查最新块高计算延迟）。
	// Optional adapter used to fetch live chain head for lag calculation.
	Adapter ports.ChainAdapter
}

// transferDTO 是对外 JSON 序列化的转账记录视图，金额统一用十进制字符串避免精度丢失。
// transferDTO is the JSON response shape for a decoded transfer, encoding amounts as decimal strings.
type transferDTO struct {
	// 记录主键 ID（Keyset 分页游标第二键）。
	// Monotonic row ID used as the keyset tie-breaker.
	ID int64 `json:"id"`
	// 首次写入该记录的任务标识。
	// Task key that first persisted this transfer.
	TaskKey string `json:"taskKey"`
	// 已记录的全部命中任务。
	// All recorded matching tasks.
	TaskKeys []string `json:"taskKeys"`
	// 所在区块高度。
	// Block height.
	BlockHeight uint64 `json:"blockHeight"`
	// 交易哈希。
	// Transaction hash.
	TxHash string `json:"txHash"`
	// 事件定位标识（logIndex 或原生转账 "tx"）。
	// Event position locator.
	EventIndex string `json:"eventIndex"`
	// 代币合约地址（原生币为 "NATIVE"）。
	// Token contract address (or "NATIVE").
	TokenAddress string `json:"tokenAddress"`
	// 可选代币符号（从 chain_token 关联）。
	// Optional token symbol enriched from chain_token.
	TokenSymbol string `json:"tokenSymbol,omitempty"`
	// 可选代币小数位数（从 chain_token 关联）。
	// Optional token decimals enriched from chain_token.
	TokenDecimals int `json:"tokenDecimals,omitempty"`
	// 转出方地址。
	// Sender address.
	FromAddress string `json:"fromAddress"`
	// 接收方地址。
	// Recipient address.
	ToAddress string `json:"toAddress"`
	// 最小单位精确金额（十进制字符串，防 JS Number 丢失 uint256 精度）。
	// Exact base-unit amount as a decimal string.
	AmountRaw string `json:"amountRaw"`
	// 资产类别（NATIVE / TOKEN / NFT）。
	// Asset type category.
	TransferType string `json:"transferType"`
	// 解码器名称。
	// Decoder name.
	DecoderName string `json:"decoderName"`
	// 解码器版本号。
	// Decoder version.
	DecoderVersion string `json:"decoderVersion"`
}

// Server 提供基于标准库 net/http 的多链索引查询、状态与监控指标 API。
// Server provides the multi-chain query, status, and metrics HTTP API using only stdlib net/http.
type Server struct {
	// 只读业务查询存储（PG 或内存）。
	// Read-only query persistence contract.
	store ports.QueryStore
	// 可选管理后台 CRUD 存储（监听地址、Webhook、死信队列）。
	// Optional admin CRUD persistence contract.
	admin ports.AdminStore
	// 可选历史回填任务存储（支持 RPC 区间与 Alchemy 双模式）。
	// Optional historical backfill job store.
	backfill ports.BackfillStore
	// 可选同步缺口登记存储（查询与标记 4444 历史裁剪区间）。
	// Optional sync gap registry store.
	gaps ports.GapStore
	// 记录每个网络已注册的历史 API 提供方名称列表（仅含名称，绝不暴露 URL 或密钥）。
	// Registered history API provider names per network (never exposes secrets).
	historyProviders map[uint64][]string
	// 默认链的 RPC 适配器（查询链头计算延迟）。
	// Default chain RPC adapter.
	adapter ports.ChainAdapter
	// 登录鉴权管理器（签发与校验 HMAC Bearer Token）。
	// Admin bearer-token authentication manager.
	auth *AuthManager
	// 结构化日志记录器。
	// Structured logger instance.
	logger *slog.Logger
	// 默认链网络 ID。
	// Default chain network ID.
	chainNetworkID uint64
	// 已注册的全部链网络列表（用于 /api/v1/chains 展示）。
	// Registered chain targets returned by /api/v1/chains.
	networks []NetworkTarget
	// 网络名到目标配置的索引映射（支持 ?network= O(1) 切换）。
	// Lookup map from network key to target config.
	networkByKey map[string]NetworkTarget
	// 标准库 HTTP 路由复用器。
	// Standard library HTTP ServeMux router.
	mux *http.ServeMux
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
	if bf, ok := store.(ports.BackfillStore); ok {
		s.backfill = bf
	}
	if gs, ok := store.(ports.GapStore); ok {
		s.gaps = gs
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
	s.registerBackfillRoutes()
	s.registerGapRoutes()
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

// resolveNetwork 根据可选 ?network= 参数选择目标链网络；未在运行时挂载时自动回查数据库历史链（只读无 Adapter）。
// resolveNetwork selects the target network from ?network=, falling back to persisted historical DB networks when inactive.
func (s *Server) resolveNetwork(r *http.Request) (NetworkTarget, bool) {
	key := strings.TrimSpace(r.URL.Query().Get("network"))
	if key == "" {
		ct := ""
		if s.adapter != nil {
			ct = string(s.adapter.ChainType())
		}
		return NetworkTarget{
			Network:        s.defaultNetworkName(),
			ChainNetworkID: s.chainNetworkID,
			ChainType:      ct,
			Adapter:        s.adapter,
		}, true
	}
	if target, ok := s.networkByKey[key]; ok {
		if target.ChainType == "" && target.Adapter != nil {
			target.ChainType = string(target.Adapter.ChainType())
		}
		return target, true
	}
	if s.store != nil {
		if dbNets, err := s.store.ListNetworks(r.Context()); err == nil {
			for _, n := range dbNets {
				if n.Network == key {
					return NetworkTarget{
						Network:        n.Network,
						ChainNetworkID: n.ID,
						ChainType:      string(n.ChainType),
					}, true
				}
			}
		}
	}
	return NetworkTarget{}, false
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

// handleChains 处理 GET /api/v1/chains，合并返回当前运行采集的链与数据库中已有的历史只读链。
// handleChains returns both actively mounted networks and inactive historical networks stored in DB.
func (s *Server) handleChains(w http.ResponseWriter, r *http.Request) {
	type chainDTO struct {
		ChainNetworkID uint64 `json:"chainNetworkId"`
		Network        string `json:"network"`
		ChainType      string `json:"chainType,omitempty"`
		IsDefault      bool   `json:"isDefault"`
		Active         bool   `json:"active"`
	}
	items := make([]chainDTO, 0, len(s.networks))
	seen := make(map[string]struct{}, len(s.networks))
	for i, n := range s.networks {
		if n.Network == "" {
			continue
		}
		ct := n.ChainType
		if ct == "" && n.Adapter != nil {
			ct = string(n.Adapter.ChainType())
		}
		items = append(items, chainDTO{
			ChainNetworkID: n.ChainNetworkID,
			Network:        n.Network,
			ChainType:      ct,
			IsDefault:      i == 0,
			Active:         n.Adapter != nil,
		})
		seen[n.Network] = struct{}{}
	}
	if s.store != nil {
		if dbNets, err := s.store.ListNetworks(r.Context()); err == nil {
			for _, n := range dbNets {
				if _, exists := seen[n.Network]; exists {
					continue
				}
				items = append(items, chainDTO{
					ChainNetworkID: n.ID,
					Network:        n.Network,
					ChainType:      string(n.ChainType),
					IsDefault:      len(items) == 0,
					Active:         false,
				})
				seen[n.Network] = struct{}{}
			}
		}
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
			TaskKeys:       row.TaskKeys,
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
