package middleware

import (
	"log/slog"
	"net/http"
	"time"
)

// statusRecorder 包装 http.ResponseWriter 以捕获处理器实际写入的 HTTP 状态码。
// statusRecorder wraps http.ResponseWriter to capture the HTTP status code written by handlers.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

// WriteHeader 记录状态码并透传给底层 ResponseWriter。
// WriteHeader captures the status code and delegates to the underlying ResponseWriter.
func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

// RequestLogger 记录每个 HTTP 请求的方法、路径、状态码与耗时（不打印 query 参数，防止敏感筛选信息泄露）。
// RequestLogger logs method, path, status code, and latency for each HTTP request without leaking query strings.
func RequestLogger(logger *slog.Logger, next http.Handler) http.Handler {
	if logger == nil {
		logger = slog.Default()
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		logger.Info("http request",
			"method", r.Method,
			"path", r.URL.Path,
			"status", rec.status,
			"durationMs", time.Since(start).Milliseconds(),
		)
	})
}
