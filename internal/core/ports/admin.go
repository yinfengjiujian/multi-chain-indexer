package ports

import (
	"context"

	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
)

// AdminStore 定义管理后台对监听地址、Webhook 端点/投递队列与死信队列的读写契约。
// AdminStore defines admin console persistence operations for watched addresses, webhooks, and the DLQ.
type AdminStore interface {
	ListWatchedAddresses(ctx context.Context, chainNetworkID uint64) ([]model.WatchedAddress, error)
	CreateWatchedAddress(ctx context.Context, chainNetworkID uint64, address, label string, enabled bool) (model.WatchedAddress, error)
	UpdateWatchedAddress(ctx context.Context, chainNetworkID uint64, id int64, label *string, enabled *bool) (model.WatchedAddress, error)
	DeleteWatchedAddress(ctx context.Context, chainNetworkID uint64, id int64) error

	ListWebhookEndpoints(ctx context.Context, chainNetworkID uint64) ([]model.WebhookEndpoint, error)
	CreateWebhookEndpoint(ctx context.Context, ep model.WebhookEndpoint) (model.WebhookEndpoint, error)
	UpdateWebhookEndpoint(ctx context.Context, chainNetworkID uint64, id int64, url *string, secretEnvKey *string, events *[]string, enabled *bool) (model.WebhookEndpoint, error)
	DeleteWebhookEndpoint(ctx context.Context, chainNetworkID uint64, id int64) error

	ListWebhookDeliveries(ctx context.Context, chainNetworkID uint64, status string, limit int) ([]model.WebhookDelivery, error)
	RetryWebhookDelivery(ctx context.Context, chainNetworkID uint64, id int64) error

	ListFailedEvents(ctx context.Context, chainNetworkID uint64, status string, limit int) ([]model.FailedEvent, error)
	UpdateFailedEventStatus(ctx context.Context, chainNetworkID uint64, id int64, status string) error
}
