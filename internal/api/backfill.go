package api

import (
	"net/http"
	"strings"
	"time"

	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
)

// WithHistoryProviders 注入各链网络已注册的历史 API 提供方名称（如 alchemy / trongrid / helius）。
// WithHistoryProviders records per-network ready history provider keys without exposing secrets.
func (s *Server) WithHistoryProviders(providers map[uint64][]string) *Server {
	s.historyProviders = providers
	return s
}

// WithAlchemyReady 兼容便捷方法：将 alchemy 就绪布尔映射写入 historyProviders。
// WithAlchemyReady is a convenience wrapper recording alchemy readiness per network.
func (s *Server) WithAlchemyReady(ready map[uint64]bool) *Server {
	out := make(map[uint64][]string, len(ready))
	for netID, ok := range ready {
		if ok {
			out[netID] = []string{"alchemy"}
		}
	}
	s.historyProviders = out
	return s
}

// hasProvider 检查指定网络是否已配置某个历史 API 插件。
// hasProvider reports whether mode is configured for chainNetworkID.
func (s *Server) hasProvider(chainNetworkID uint64, mode string) bool {
	for _, name := range s.historyProviders[chainNetworkID] {
		if strings.EqualFold(name, mode) {
			return true
		}
	}
	return false
}

// registerBackfillRoutes 注册历史回填任务管理与配置状态查询接口。
// registerBackfillRoutes registers auth-protected historical backfill API routes.
func (s *Server) registerBackfillRoutes() {
	s.mux.HandleFunc("GET /api/v1/backfill-config", s.requireAuth(s.handleBackfillConfig))
	s.mux.HandleFunc("GET /api/v1/backfill-jobs", s.requireAuth(s.handleListBackfillJobs))
	s.mux.HandleFunc("POST /api/v1/backfill-jobs", s.requireAuth(s.handleCreateBackfillJob))
	s.mux.HandleFunc("POST /api/v1/backfill-jobs/{id}/cancel", s.requireAuth(s.handleCancelBackfillJob))
}

// requireBackfill 校验 BackfillStore 可用性并解析目标链网络。
// requireBackfill verifies BackfillStore availability and resolves ?network=.
func (s *Server) requireBackfill(w http.ResponseWriter, r *http.Request) (NetworkTarget, bool) {
	if s.backfill == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "backfill store not configured"})
		return NetworkTarget{}, false
	}
	target, ok := s.resolveNetwork(r)
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unknown network"})
		return NetworkTarget{}, false
	}
	return target, true
}

// handleBackfillConfig 返回当前网络的链类型与已就绪历史 API 提供方列表（绝不回显 Key 或 URL）。
// handleBackfillConfig reports chain type and ready history providers for the active network.
func (s *Server) handleBackfillConfig(w http.ResponseWriter, r *http.Request) {
	target, ok := s.resolveNetwork(r)
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unknown network"})
		return
	}
	providers := s.historyProviders[target.ChainNetworkID]
	if providers == nil {
		providers = []string{}
	}
	chainType := target.ChainType
	if chainType == "" && target.Adapter != nil {
		chainType = string(target.Adapter.ChainType())
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"network":         target.Network,
		"chainNetworkId":  target.ChainNetworkID,
		"chainType":       chainType,
		"alchemyReady":    s.hasProvider(target.ChainNetworkID, "alchemy"),
		"providers":       providers,
		"rpcRangeReady":   target.Adapter != nil,
		"expectedEnvHint": "ALCHEMY_SEPOLIA_RPC_URL / ALCHEMY_MAINNET_RPC_URL",
	})
}

// handleListBackfillJobs 查询指定链网络的回填任务列表（支持 ?mode=&status=&limit=）。
// handleListBackfillJobs lists backfill jobs filtered by optional mode and status.
func (s *Server) handleListBackfillJobs(w http.ResponseWriter, r *http.Request) {
	target, ok := s.requireBackfill(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	items, err := s.backfill.ListBackfillJobs(
		r.Context(),
		target.ChainNetworkID,
		strings.TrimSpace(q.Get("mode")),
		strings.TrimSpace(q.Get("status")),
		parseIntDefault(q.Get("limit"), 50),
	)
	if err != nil {
		writeAdminErr(w, err)
		return
	}
	if items == nil {
		items = []model.BackfillJob{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "count": len(items)})
}

// handleCreateBackfillJob 创建一条新的历史回填任务（支持 rpc_range 高度/时间区间 或 alchemy 全历史）。
// handleCreateBackfillJob validates and creates a pending rpc_range or alchemy backfill job.
func (s *Server) handleCreateBackfillJob(w http.ResponseWriter, r *http.Request) {
	target, ok := s.requireBackfill(w, r)
	if !ok {
		return
	}
	var req struct {
		Mode       string   `json:"mode"`
		TaskKey    string   `json:"taskKey"`
		Addresses  []string `json:"addresses"`
		Categories []string `json:"categories"`
		FromHeight uint64   `json:"fromHeight"`
		ToHeight   uint64   `json:"toHeight"`
		FromTime   string   `json:"fromTime"`
		ToTime     string   `json:"toTime"`
	}
	if !decodeJSONBody(w, r, &req) {
		return
	}

	mode := model.BackfillMode(strings.ToLower(strings.TrimSpace(req.Mode)))
	if mode == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "mode is required (rpc_range or a configured history provider)"})
		return
	}
	if mode != model.BackfillModeRPCRange && !s.hasProvider(target.ChainNetworkID, string(mode)) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "history provider not configured for this network: " + string(mode)})
		return
	}
	if len(req.Addresses) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "addresses must not be empty"})
		return
	}
	cleanAddrs := make([]string, 0, len(req.Addresses))
	for _, raw := range req.Addresses {
		if norm := normalizeQueryAddr(raw); norm != "" {
			cleanAddrs = append(cleanAddrs, norm)
		}
	}
	if len(cleanAddrs) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "addresses must contain at least one valid entry"})
		return
	}

	var fromTime, toTime *time.Time
	if s := strings.TrimSpace(req.FromTime); s != "" {
		t, err := parseFlexibleTime(s)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid fromTime (use RFC3339 or YYYY-MM-DDTHH:MM)"})
			return
		}
		fromTime = &t
	}
	if s := strings.TrimSpace(req.ToTime); s != "" {
		t, err := parseFlexibleTime(s)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid toTime (use RFC3339 or YYYY-MM-DDTHH:MM)"})
			return
		}
		toTime = &t
	}
	if fromTime != nil && toTime != nil && fromTime.After(*toTime) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "fromTime must not be after toTime"})
		return
	}
	if req.ToHeight > 0 && req.FromHeight > req.ToHeight {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "fromHeight must not exceed toHeight"})
		return
	}

	cats := req.Categories
	if len(cats) == 0 {
		if mode == model.BackfillModeAlchemy {
			cats = []string{"external", "internal", "erc20", "erc721"}
		} else if mode == model.BackfillModeRPCRange {
			cats = []string{"erc20", "erc721"}
		}
	}
	taskKey := strings.TrimSpace(req.TaskKey)
	if taskKey == "" {
		if mode == model.BackfillModeRPCRange {
			taskKey = "backfill_rpc"
		} else {
			taskKey = "backfill_" + string(mode)
		}
	}

	job, err := s.backfill.CreateBackfillJob(r.Context(), model.BackfillJob{
		ChainNetworkID: target.ChainNetworkID,
		Mode:           mode,
		TaskKey:        taskKey,
		Addresses:      cleanAddrs,
		Categories:     cats,
		FromHeight:     req.FromHeight,
		ToHeight:       req.ToHeight,
		FromTime:       fromTime,
		ToTime:         toTime,
	})
	if err != nil {
		writeAdminErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, job)
}

// handleCancelBackfillJob 取消指定待执行或运行中的回填任务。
// handleCancelBackfillJob cancels a pending or running backfill job.
func (s *Server) handleCancelBackfillJob(w http.ResponseWriter, r *http.Request) {
	target, ok := s.requireBackfill(w, r)
	if !ok {
		return
	}
	id, ok := parsePathID(w, r)
	if !ok {
		return
	}
	if err := s.backfill.CancelBackfillJob(r.Context(), target.ChainNetworkID, id); err != nil {
		writeAdminErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "cancelled"})
}

// parseFlexibleTime 兼容标准 RFC3339 与浏览器 datetime-local 字符串（按本地/UTC 解析）。
// parseFlexibleTime parses RFC3339 or HTML datetime-local timestamps into UTC time.Time.
func parseFlexibleTime(raw string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t.UTC(), nil
	}
	if t, err := time.ParseInLocation("2006-01-02T15:04", raw, time.UTC); err == nil {
		return t, nil
	}
	if t, err := time.ParseInLocation("2006-01-02T15:04:05", raw, time.UTC); err == nil {
		return t, nil
	}
	return time.Parse("2006-01-02", raw)
}
