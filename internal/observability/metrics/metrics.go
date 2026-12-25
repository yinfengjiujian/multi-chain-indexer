package metrics

import (
	"fmt"
	"net/http"
	"sort"
	"sync"
)

// Registry 提供零多余依赖的 Prometheus 文本格式指标收集器（支持 Gauge 与 Counter）。
// Registry provides a zero-dependency Prometheus text-format metrics collector supporting gauges and counters.
type Registry struct {
	// 读写锁，保护 gauges 与 counters 在多协程并发更新和 /metrics 抓取时不发生数据竞争。
	// Read-write mutex guarding gauges and counters against concurrent mutation and scrapes.
	mu sync.RWMutex
	// 仪表盘指标（可增可减的瞬时值，如 indexer_up=1、延迟 lag）。
	// Gauge metrics representing point-in-time values (e.g., indexer_up=1, lag).
	gauges map[string]float64
	// 计数器指标（只增不减的累计值，如已入库区块总数、错误总数）。
	// Counter metrics representing monotonically increasing totals (e.g., blocks ingested, errors).
	counters map[string]uint64
}

// NewRegistry 创建一个空的 metrics Registry。
// NewRegistry creates an empty metrics Registry.
func NewRegistry() *Registry {
	return &Registry{
		gauges:   make(map[string]float64),
		counters: make(map[string]uint64),
	}
}

// SetGauge 设置指定指标名的当前数值（并发安全）。
// SetGauge sets the current value of a gauge metric in a concurrency-safe manner.
func (r *Registry) SetGauge(name string, value float64) {
	r.mu.Lock()
	r.gauges[name] = value
	r.mu.Unlock()
}

// AddCounter 为指定计数器累加增量（并发安全）。
// AddCounter increments a counter metric by delta in a concurrency-safe manner.
func (r *Registry) AddCounter(name string, delta uint64) {
	r.mu.Lock()
	r.counters[name] += delta
	r.mu.Unlock()
}

// Handler 返回遵循 Prometheus 0.0.4 文本暴露格式的 http.Handler。
// Handler returns an http.Handler emitting metrics in Prometheus 0.0.4 text exposition format.
func (r *Registry) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		r.mu.RLock()
		gaugeKeys := sortedMapKeys(r.gauges)
		counterKeys := sortedMapKeys(r.counters)
		gaugesCopy := make(map[string]float64, len(r.gauges))
		for k, v := range r.gauges {
			gaugesCopy[k] = v
		}
		countersCopy := make(map[string]uint64, len(r.counters))
		for k, v := range r.counters {
			countersCopy[k] = v
		}
		r.mu.RUnlock()

		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		for _, k := range gaugeKeys {
			_, _ = fmt.Fprintf(w, "# TYPE %s gauge\n%s %g\n", k, k, gaugesCopy[k])
		}
		for _, k := range counterKeys {
			_, _ = fmt.Fprintf(w, "# TYPE %s counter\n%s %d\n", k, k, countersCopy[k])
		}
	})
}

// sortedMapKeys 返回 map 键按字典序排列的切片，确保指标输出稳定。
// sortedMapKeys returns sorted keys of a map for deterministic metrics output.
func sortedMapKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
