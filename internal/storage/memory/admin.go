package memory

import (
	"context"
	"fmt"
	"strings"
	"time"

	coreerrors "github.com/yinfengjiujian/multi-chain-indexer/internal/core/errors"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/ports"
)

// 编译期断言，确保 IngestMemoryStore 实现 ports.AdminStore 接口。
// Compile-time check ensuring IngestMemoryStore satisfies ports.AdminStore.
var _ ports.AdminStore = (*IngestMemoryStore)(nil)

// ListWatchedAddresses 返回指定链网络下的全部监听地址（按 ID 降序）。
// ListWatchedAddresses returns watched addresses for the given network in descending ID order.
func (m *IngestMemoryStore) ListWatchedAddresses(_ context.Context, chainNetworkID uint64) ([]model.WatchedAddress, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []model.WatchedAddress
	for i := len(m.watched) - 1; i >= 0; i-- {
		if m.watched[i].ChainNetworkID == chainNetworkID {
			out = append(out, m.watched[i])
		}
	}
	return out, nil
}

// CreateWatchedAddress 在内存中幂等新增或更新监听地址。
// CreateWatchedAddress upserts a watched address in memory.
func (m *IngestMemoryStore) CreateWatchedAddress(_ context.Context, chainNetworkID uint64, address, label string, enabled bool) (model.WatchedAddress, error) {
	addr := normalizeMemAddr(address)
	if addr == "" {
		return model.WatchedAddress{}, fmt.Errorf("address must not be empty")
	}
	now := time.Now().UTC()
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.watched {
		if m.watched[i].ChainNetworkID == chainNetworkID && m.watched[i].Address == addr {
			m.watched[i].Label = strings.TrimSpace(label)
			m.watched[i].Enabled = enabled
			m.watched[i].UpdatedAt = now
			return m.watched[i], nil
		}
	}
	item := model.WatchedAddress{
		ID:             m.nextAdminID,
		ChainNetworkID: chainNetworkID,
		Address:        addr,
		Label:          strings.TrimSpace(label),
		Enabled:        enabled,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	m.nextAdminID++
	m.watched = append(m.watched, item)
	return item, nil
}

// UpdateWatchedAddress 更新内存监听地址备注或启用状态。
// UpdateWatchedAddress updates label/enabled on an in-memory watched address.
func (m *IngestMemoryStore) UpdateWatchedAddress(_ context.Context, chainNetworkID uint64, id int64, label *string, enabled *bool) (model.WatchedAddress, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.watched {
		if m.watched[i].ChainNetworkID == chainNetworkID && m.watched[i].ID == id {
			if label != nil {
				m.watched[i].Label = *label
			}
			if enabled != nil {
				m.watched[i].Enabled = *enabled
			}
			m.watched[i].UpdatedAt = time.Now().UTC()
			return m.watched[i], nil
		}
	}
	return model.WatchedAddress{}, coreerrors.ErrNotFound
}

// DeleteWatchedAddress 从内存移除指定监听地址。
// DeleteWatchedAddress removes a watched address by network and ID.
func (m *IngestMemoryStore) DeleteWatchedAddress(_ context.Context, chainNetworkID uint64, id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.watched {
		if m.watched[i].ChainNetworkID == chainNetworkID && m.watched[i].ID == id {
			m.watched = append(m.watched[:i], m.watched[i+1:]...)
			return nil
		}
	}
	return coreerrors.ErrNotFound
}

// ListWebhookEndpoints 返回指定链网络下的全部 Webhook 端点（按 ID 降序）。
// ListWebhookEndpoints returns webhook endpoints for the given network in descending ID order.
func (m *IngestMemoryStore) ListWebhookEndpoints(_ context.Context, chainNetworkID uint64) ([]model.WebhookEndpoint, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []model.WebhookEndpoint
	for i := len(m.endpoints) - 1; i >= 0; i-- {
		if m.endpoints[i].ChainNetworkID == chainNetworkID {
			out = append(out, m.endpoints[i])
		}
	}
	return out, nil
}

// CreateWebhookEndpoint 在内存中幂等新增或更新 Webhook 端点。
// CreateWebhookEndpoint upserts a webhook endpoint in memory.
func (m *IngestMemoryStore) CreateWebhookEndpoint(_ context.Context, ep model.WebhookEndpoint) (model.WebhookEndpoint, error) {
	now := time.Now().UTC()
	name := strings.TrimSpace(ep.Name)
	events := append([]string(nil), ep.Events...)
	if events == nil {
		events = []string{}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.endpoints {
		if m.endpoints[i].ChainNetworkID == ep.ChainNetworkID && m.endpoints[i].Name == name {
			m.endpoints[i].URL = strings.TrimSpace(ep.URL)
			m.endpoints[i].SecretEnvKey = strings.TrimSpace(ep.SecretEnvKey)
			m.endpoints[i].Events = events
			m.endpoints[i].Enabled = ep.Enabled
			m.endpoints[i].UpdatedAt = now
			return m.endpoints[i], nil
		}
	}
	created := model.WebhookEndpoint{
		ID:             m.nextAdminID,
		ChainNetworkID: ep.ChainNetworkID,
		Name:           name,
		URL:            strings.TrimSpace(ep.URL),
		SecretEnvKey:   strings.TrimSpace(ep.SecretEnvKey),
		Events:         events,
		Enabled:        ep.Enabled,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	m.nextAdminID++
	m.endpoints = append(m.endpoints, created)
	return created, nil
}

// UpdateWebhookEndpoint 更新内存 Webhook 端点配置。
// UpdateWebhookEndpoint updates mutable fields on an in-memory webhook endpoint.
func (m *IngestMemoryStore) UpdateWebhookEndpoint(
	_ context.Context,
	chainNetworkID uint64,
	id int64,
	url *string,
	secretEnvKey *string,
	events *[]string,
	enabled *bool,
) (model.WebhookEndpoint, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.endpoints {
		if m.endpoints[i].ChainNetworkID == chainNetworkID && m.endpoints[i].ID == id {
			if url != nil {
				m.endpoints[i].URL = *url
			}
			if secretEnvKey != nil {
				m.endpoints[i].SecretEnvKey = *secretEnvKey
			}
			if events != nil {
				cp := append([]string(nil), (*events)...)
				if cp == nil {
					cp = []string{}
				}
				m.endpoints[i].Events = cp
			}
			if enabled != nil {
				m.endpoints[i].Enabled = *enabled
			}
			m.endpoints[i].UpdatedAt = time.Now().UTC()
			return m.endpoints[i], nil
		}
	}
	return model.WebhookEndpoint{}, coreerrors.ErrNotFound
}

// DeleteWebhookEndpoint 删除内存 Webhook 端点及关联投递记录。
// DeleteWebhookEndpoint deletes an in-memory webhook endpoint and its deliveries.
func (m *IngestMemoryStore) DeleteWebhookEndpoint(_ context.Context, chainNetworkID uint64, id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	found := false
	for i := range m.endpoints {
		if m.endpoints[i].ChainNetworkID == chainNetworkID && m.endpoints[i].ID == id {
			m.endpoints = append(m.endpoints[:i], m.endpoints[i+1:]...)
			found = true
			break
		}
	}
	if !found {
		return coreerrors.ErrNotFound
	}
	kept := m.deliveries[:0]
	for _, d := range m.deliveries {
		if d.EndpointID != id {
			kept = append(kept, d)
		}
	}
	m.deliveries = kept
	return nil
}

// ListWebhookDeliveries 返回内存中的 Webhook 投递记录（支持状态筛选）。
// ListWebhookDeliveries returns in-memory webhook delivery rows with optional status filter.
func (m *IngestMemoryStore) ListWebhookDeliveries(_ context.Context, chainNetworkID uint64, status string, limit int) ([]model.WebhookDelivery, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []model.WebhookDelivery
	for i := len(m.deliveries) - 1; i >= 0; i-- {
		d := m.deliveries[i]
		if d.ChainNetworkID != chainNetworkID {
			continue
		}
		if status != "" && d.Status != status {
			continue
		}
		out = append(out, d)
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

// RetryWebhookDelivery 将指定内存投递记录重置为 pending。
// RetryWebhookDelivery resets an in-memory webhook delivery row to pending.
func (m *IngestMemoryStore) RetryWebhookDelivery(_ context.Context, chainNetworkID uint64, id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.deliveries {
		if m.deliveries[i].ChainNetworkID == chainNetworkID && m.deliveries[i].ID == id && m.deliveries[i].Status != "revoked" {
			m.deliveries[i].DispatchStarted = m.deliveries[i].DispatchStarted || m.deliveries[i].AttemptCount > 0 || m.deliveries[i].Status == "delivered"
			m.deliveries[i].Status = "pending"
			m.deliveries[i].AttemptCount = 0
			m.deliveries[i].LastError = ""
			m.deliveries[i].NextRetryAt = nil
			m.deliveries[i].UpdatedAt = time.Now().UTC()
			return nil
		}
	}
	return coreerrors.ErrNotFound
}

// ListFailedEvents 返回内存中的死信队列记录（支持状态筛选）。
// ListFailedEvents returns in-memory DLQ rows with optional status filter.
func (m *IngestMemoryStore) ListFailedEvents(_ context.Context, chainNetworkID uint64, status string, limit int) ([]model.FailedEvent, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []model.FailedEvent
	for i := len(m.failedEvts) - 1; i >= 0; i-- {
		fe := m.failedEvts[i]
		if fe.ChainNetworkID != chainNetworkID {
			continue
		}
		if status != "" && fe.Status != status {
			continue
		}
		out = append(out, fe)
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

// EnqueueFailedEvent 幂等将解码失败的毒丸事件写入内存死信队列。
// EnqueueFailedEvent idempotently inserts or updates a DLQ entry in memory.
func (m *IngestMemoryStore) EnqueueFailedEvent(_ context.Context, ev model.FailedEvent) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.failedEvts {
		cur := &m.failedEvts[i]
		if cur.ChainNetworkID == ev.ChainNetworkID && cur.TaskKey == ev.TaskKey &&
			cur.TxHash == ev.TxHash && cur.EventIndex == ev.EventIndex {
			cur.ErrorMessage = ev.ErrorMessage
			cur.RetryCount++
			cur.UpdatedAt = time.Now().UTC()
			return nil
		}
	}
	ev.ID = int64(len(m.failedEvts) + 1)
	if ev.Status == "" {
		ev.Status = "open"
	}
	now := time.Now().UTC()
	ev.CreatedAt = now
	ev.UpdatedAt = now
	m.failedEvts = append(m.failedEvts, ev)
	return nil
}

// UpdateFailedEventStatus 更新内存死信记录状态。
// UpdateFailedEventStatus updates status on an in-memory DLQ entry.
func (m *IngestMemoryStore) UpdateFailedEventStatus(_ context.Context, chainNetworkID uint64, id int64, status string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.failedEvts {
		if m.failedEvts[i].ChainNetworkID == chainNetworkID && m.failedEvts[i].ID == id {
			m.failedEvts[i].Status = status
			m.failedEvts[i].UpdatedAt = time.Now().UTC()
			return nil
		}
	}
	return coreerrors.ErrNotFound
}

// SeedAdminRecords 供单元测试预置 Webhook 投递或死信记录。
// SeedAdminRecords seeds delivery and failed-event fixtures for unit tests.
func (m *IngestMemoryStore) SeedAdminRecords(deliveries []model.WebhookDelivery, failed []model.FailedEvent) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.deliveries = append(m.deliveries, deliveries...)
	m.failedEvts = append(m.failedEvts, failed...)
}

// normalizeMemAddr 对 0x 前缀 EVM 地址转小写，保留 Base58 大小写。
// normalizeMemAddr lowercases 0x-prefixed EVM addresses while preserving Base58 case.
func normalizeMemAddr(raw string) string {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, "0x") || strings.HasPrefix(s, "0X") {
		return strings.ToLower(s)
	}
	return s
}
