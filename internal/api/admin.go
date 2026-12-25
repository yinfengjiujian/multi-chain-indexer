package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	coreerrors "github.com/yinfengjiujian/multi-chain-indexer/internal/core/errors"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/ports"
)

// WithAdminStore 显式注入管理后台 CRUD 存储实例。
// WithAdminStore explicitly injects the AdminStore used by management routes.
func (s *Server) WithAdminStore(admin ports.AdminStore) *Server {
	s.admin = admin
	return s
}

// registerAdminRoutes 注册受登录鉴权保护的监听地址、Webhook 与死信队列管理接口。
// registerAdminRoutes registers auth-protected CRUD routes for watched addresses, webhooks, and DLQ.
func (s *Server) registerAdminRoutes() {
	s.mux.HandleFunc("GET /api/v1/watched-addresses", s.requireAuth(s.handleListWatchedAddresses))
	s.mux.HandleFunc("POST /api/v1/watched-addresses", s.requireAuth(s.handleCreateWatchedAddress))
	s.mux.HandleFunc("PATCH /api/v1/watched-addresses/{id}", s.requireAuth(s.handleUpdateWatchedAddress))
	s.mux.HandleFunc("DELETE /api/v1/watched-addresses/{id}", s.requireAuth(s.handleDeleteWatchedAddress))

	s.mux.HandleFunc("GET /api/v1/webhooks", s.requireAuth(s.handleListWebhooks))
	s.mux.HandleFunc("POST /api/v1/webhooks", s.requireAuth(s.handleCreateWebhook))
	s.mux.HandleFunc("PATCH /api/v1/webhooks/{id}", s.requireAuth(s.handleUpdateWebhook))
	s.mux.HandleFunc("DELETE /api/v1/webhooks/{id}", s.requireAuth(s.handleDeleteWebhook))

	s.mux.HandleFunc("GET /api/v1/webhook-deliveries", s.requireAuth(s.handleListWebhookDeliveries))
	s.mux.HandleFunc("POST /api/v1/webhook-deliveries/{id}/retry", s.requireAuth(s.handleRetryWebhookDelivery))

	s.mux.HandleFunc("GET /api/v1/failed-events", s.requireAuth(s.handleListFailedEvents))
	s.mux.HandleFunc("POST /api/v1/failed-events/{id}/status", s.requireAuth(s.handleUpdateFailedEventStatus))
}

// requireAdmin 校验 AdminStore 是否可用并解析目标链网络。
// requireAdmin verifies AdminStore availability and resolves the selected ?network= target.
func (s *Server) requireAdmin(w http.ResponseWriter, r *http.Request) (NetworkTarget, bool) {
	if s.admin == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "admin store not configured"})
		return NetworkTarget{}, false
	}
	target, ok := s.resolveNetwork(r)
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unknown network"})
		return NetworkTarget{}, false
	}
	return target, true
}

// handleListWatchedAddresses 返回当前链网络的全部监听地址。
// handleListWatchedAddresses lists all watched addresses for the target network.
func (s *Server) handleListWatchedAddresses(w http.ResponseWriter, r *http.Request) {
	target, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	items, err := s.admin.ListWatchedAddresses(r.Context(), target.ChainNetworkID)
	if err != nil {
		writeAdminErr(w, err)
		return
	}
	if items == nil {
		items = []model.WatchedAddress{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "count": len(items)})
}

// handleCreateWatchedAddress 新增或更新一条监听地址配置。
// handleCreateWatchedAddress creates or updates a watched address row.
func (s *Server) handleCreateWatchedAddress(w http.ResponseWriter, r *http.Request) {
	target, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	var req struct {
		Address string `json:"address"`
		Label   string `json:"label"`
		Enabled *bool  `json:"enabled"`
	}
	if !decodeJSONBody(w, r, &req) {
		return
	}
	addr := strings.TrimSpace(req.Address)
	if addr == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "address is required"})
		return
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	item, err := s.admin.CreateWatchedAddress(r.Context(), target.ChainNetworkID, addr, req.Label, enabled)
	if err != nil {
		writeAdminErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, item)
}

// handleUpdateWatchedAddress 更新指定监听地址的备注标签或启停状态。
// handleUpdateWatchedAddress updates label and/or enabled flag on a watched address.
func (s *Server) handleUpdateWatchedAddress(w http.ResponseWriter, r *http.Request) {
	target, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	id, ok := parsePathID(w, r)
	if !ok {
		return
	}
	var req struct {
		Label   *string `json:"label"`
		Enabled *bool   `json:"enabled"`
	}
	if !decodeJSONBody(w, r, &req) {
		return
	}
	item, err := s.admin.UpdateWatchedAddress(r.Context(), target.ChainNetworkID, id, req.Label, req.Enabled)
	if err != nil {
		writeAdminErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, item)
}

// handleDeleteWatchedAddress 删除指定监听地址。
// handleDeleteWatchedAddress deletes a watched address by ID.
func (s *Server) handleDeleteWatchedAddress(w http.ResponseWriter, r *http.Request) {
	target, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	id, ok := parsePathID(w, r)
	if !ok {
		return
	}
	if err := s.admin.DeleteWatchedAddress(r.Context(), target.ChainNetworkID, id); err != nil {
		writeAdminErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

// handleListWebhooks 返回当前链网络的全部 Webhook 回调端点。
// handleListWebhooks lists all webhook endpoints for the target network.
func (s *Server) handleListWebhooks(w http.ResponseWriter, r *http.Request) {
	target, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	items, err := s.admin.ListWebhookEndpoints(r.Context(), target.ChainNetworkID)
	if err != nil {
		writeAdminErr(w, err)
		return
	}
	if items == nil {
		items = []model.WebhookEndpoint{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "count": len(items)})
}

// handleCreateWebhook 新增或更新 Webhook 端点配置（校验 HTTP/HTTPS，不接受明文密钥）。
// handleCreateWebhook creates or updates a webhook endpoint storing only secretEnvKey.
func (s *Server) handleCreateWebhook(w http.ResponseWriter, r *http.Request) {
	target, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	var req struct {
		Name         string   `json:"name"`
		URL          string   `json:"url"`
		SecretEnvKey string   `json:"secretEnvKey"`
		Events       []string `json:"events"`
		Enabled      *bool    `json:"enabled"`
	}
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Name) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name is required"})
		return
	}
	if !isValidWebhookURL(req.URL) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "url must be a valid http or https URL"})
		return
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	ep, err := s.admin.CreateWebhookEndpoint(r.Context(), model.WebhookEndpoint{
		ChainNetworkID: target.ChainNetworkID,
		Name:           req.Name,
		URL:            req.URL,
		SecretEnvKey:   req.SecretEnvKey,
		Events:         req.Events,
		Enabled:        enabled,
	})
	if err != nil {
		writeAdminErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, ep)
}

// handleUpdateWebhook 更新 Webhook 端点配置或启停状态。
// handleUpdateWebhook updates mutable webhook endpoint fields.
func (s *Server) handleUpdateWebhook(w http.ResponseWriter, r *http.Request) {
	target, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	id, ok := parsePathID(w, r)
	if !ok {
		return
	}
	var req struct {
		URL          *string   `json:"url"`
		SecretEnvKey *string   `json:"secretEnvKey"`
		Events       *[]string `json:"events"`
		Enabled      *bool     `json:"enabled"`
	}
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if req.URL != nil && !isValidWebhookURL(*req.URL) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "url must be a valid http or https URL"})
		return
	}
	ep, err := s.admin.UpdateWebhookEndpoint(r.Context(), target.ChainNetworkID, id, req.URL, req.SecretEnvKey, req.Events, req.Enabled)
	if err != nil {
		writeAdminErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ep)
}

// handleDeleteWebhook 删除 Webhook 端点及其关联投递记录。
// handleDeleteWebhook deletes a webhook endpoint by ID.
func (s *Server) handleDeleteWebhook(w http.ResponseWriter, r *http.Request) {
	target, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	id, ok := parsePathID(w, r)
	if !ok {
		return
	}
	if err := s.admin.DeleteWebhookEndpoint(r.Context(), target.ChainNetworkID, id); err != nil {
		writeAdminErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

// handleListWebhookDeliveries 查询最近 Webhook 投递审计日志，支持 ?status= 与 ?limit=。
// handleListWebhookDeliveries lists recent webhook delivery audit entries.
func (s *Server) handleListWebhookDeliveries(w http.ResponseWriter, r *http.Request) {
	target, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	items, err := s.admin.ListWebhookDeliveries(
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
		items = []model.WebhookDelivery{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "count": len(items)})
}

// handleRetryWebhookDelivery 将投递记录重置为 pending，交由后台 Worker 立即重试。
// handleRetryWebhookDelivery resets a delivery entry to pending for immediate worker retry.
func (s *Server) handleRetryWebhookDelivery(w http.ResponseWriter, r *http.Request) {
	target, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	id, ok := parsePathID(w, r)
	if !ok {
		return
	}
	if err := s.admin.RetryWebhookDelivery(r.Context(), target.ChainNetworkID, id); err != nil {
		writeAdminErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "pending"})
}

// handleListFailedEvents 查询 failed_events 死信队列记录，支持 ?status= 与 ?limit=。
// handleListFailedEvents lists DLQ entries from failed_events.
func (s *Server) handleListFailedEvents(w http.ResponseWriter, r *http.Request) {
	target, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	items, err := s.admin.ListFailedEvents(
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
		items = []model.FailedEvent{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "count": len(items)})
}

// handleUpdateFailedEventStatus 更新死信记录状态（open / ignored / replayed）。
// handleUpdateFailedEventStatus updates the triage status of a DLQ entry.
func (s *Server) handleUpdateFailedEventStatus(w http.ResponseWriter, r *http.Request) {
	target, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	id, ok := parsePathID(w, r)
	if !ok {
		return
	}
	var req struct {
		Status string `json:"status"`
	}
	if !decodeJSONBody(w, r, &req) {
		return
	}
	st := strings.TrimSpace(req.Status)
	switch st {
	case "open", "ignored", "replayed":
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "status must be open, ignored, or replayed"})
		return
	}
	if err := s.admin.UpdateFailedEventStatus(r.Context(), target.ChainNetworkID, id, st); err != nil {
		writeAdminErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": st})
}

// parsePathID 解析路径参数 {id} 为正整数。
// parsePathID parses the {id} route parameter as a positive int64.
func parsePathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	raw := strings.TrimSpace(r.PathValue("id"))
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid id"})
		return 0, false
	}
	return id, true
}

// decodeJSONBody 限制请求体大小（64KB）并反序列化 JSON。
// decodeJSONBody reads up to 64KB and decodes JSON into dst.
func decodeJSONBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 64*1024)
	if err := json.NewDecoder(r.Body).Decode(dst); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json body"})
		return false
	}
	return true
}

// isValidWebhookURL 校验回调地址仅允许合法 http / https URL。
// isValidWebhookURL accepts only http or https URLs with a non-empty host.
func isValidWebhookURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return false
	}
	return u.Scheme == "http" || u.Scheme == "https"
}

// writeAdminErr 将领域错误映射为脱敏 HTTP 状态码。
// writeAdminErr maps store errors to sanitized HTTP responses.
func writeAdminErr(w http.ResponseWriter, err error) {
	if errors.Is(err, coreerrors.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal error"})
}
