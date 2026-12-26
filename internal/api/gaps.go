package api

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
)

// registerGapRoutes 注册同步缺口（sync_gap）查询与状态更新管理接口。
// registerGapRoutes registers auth-protected sync gap query and status update routes.
func (s *Server) registerGapRoutes() {
	s.mux.HandleFunc("GET /api/v1/sync-gaps", s.requireAuth(s.handleListSyncGaps))
	s.mux.HandleFunc("POST /api/v1/sync-gaps/{id}/status", s.requireAuth(s.handleUpdateSyncGapStatus))
}

// requireGapStore 校验 GapStore 可用性并解析 ?network= 目标。
// requireGapStore verifies GapStore availability and resolves the target chain network.
func (s *Server) requireGapStore(w http.ResponseWriter, r *http.Request) (NetworkTarget, bool) {
	if s.gaps == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "sync gap store not configured"})
		return NetworkTarget{}, false
	}
	target, ok := s.resolveNetwork(r)
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unknown network"})
		return NetworkTarget{}, false
	}
	return target, true
}

// handleListSyncGaps 处理 GET /api/v1/sync-gaps，按状态筛选返回当前网络的区块同步缺口。
// handleListSyncGaps handles GET /api/v1/sync-gaps with optional status filtering.
func (s *Server) handleListSyncGaps(w http.ResponseWriter, r *http.Request) {
	target, ok := s.requireGapStore(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	items, err := s.gaps.ListSyncGaps(
		r.Context(),
		target.ChainNetworkID,
		strings.TrimSpace(q.Get("status")),
		parseIntDefault(q.Get("limit"), 50),
	)
	if err != nil {
		writeAdminErr(w, err)
		return
	}
	if items == nil {
		items = []model.SyncGap{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "count": len(items)})
}

// handleUpdateSyncGapStatus 处理 POST /api/v1/sync-gaps/{id}/status，支持将缺口标记为 backfilling / resolved / ignored / open。
// handleUpdateSyncGapStatus updates a sync gap's lifecycle status and optional linked backfill job ID.
func (s *Server) handleUpdateSyncGapStatus(w http.ResponseWriter, r *http.Request) {
	target, ok := s.requireGapStore(w, r)
	if !ok {
		return
	}
	id, ok := parsePathID(w, r)
	if !ok {
		return
	}
	// 请求体封装目标状态与可选回填任务 ID。
	// Request payload carrying target status and optional backfill job reference.
	var req struct {
		// 目标缺口状态（open / backfilling / resolved / ignored）。
		// Target gap lifecycle status.
		Status string `json:"status"`
		// 可选关联的回填任务 ID。
		// Optional linked backfill job ID.
		BackfillJobID *int64 `json:"backfillJobId"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json body"})
		return
	}
	status := model.GapStatus(strings.ToLower(strings.TrimSpace(req.Status)))
	switch status {
	case model.GapStatusOpen, model.GapStatusBackfilling, model.GapStatusResolved, model.GapStatusIgnored:
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "status must be open, backfilling, resolved, or ignored"})
		return
	}
	if err := s.gaps.UpdateSyncGapStatus(r.Context(), target.ChainNetworkID, id, status, req.BackfillJobID); err != nil {
		writeAdminErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "status": status})
}
