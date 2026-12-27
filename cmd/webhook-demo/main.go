package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"flag"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
)

// signatureHeader 携带 HMAC-SHA256 签名的请求头（与 internal/webhook 保持一致）。
// signatureHeader is the HTTP header carrying the HMAC-SHA256 digest (matches internal/webhook).
const signatureHeader = "X-Indexer-Signature"

// verifySignature 使用常量时间比较校验 sha256=<hex> 签名，防止时序攻击。
// verifySignature checks a sha256=<hex> HMAC signature using constant-time comparison.
func verifySignature(secret string, body []byte, gotHeader string) bool {
	if secret == "" {
		return true
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(body)
	want := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(strings.TrimSpace(gotHeader)), []byte(want))
}

// main 启动轻量 Webhook 验签接收演示服务，便于联调测试网/主网充币回调。
// main starts a minimal HMAC-verifying webhook receiver for local integration testing.
func main() {
	addr := flag.String("addr", ":19090", "listen address for webhook receiver")
	secretEnv := flag.String("secret-env", "WEBHOOK_SECRET", "env var containing HMAC signing secret")
	flag.Parse()

	secret := os.Getenv(*secretEnv)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /webhook", func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			http.Error(w, "read body failed", http.StatusBadRequest)
			return
		}
		sig := r.Header.Get(signatureHeader)
		if !verifySignature(secret, body, sig) {
			slog.Warn("webhook signature mismatch", "hasHeader", sig != "")
			http.Error(w, "invalid signature", http.StatusUnauthorized)
			return
		}
		slog.Info("webhook verified and received", "bytes", len(body), "payload", string(body))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})

	slog.Info("webhook-demo listening", "addr", *addr, "secretEnv", *secretEnv, "signatureRequired", secret != "")
	if err := http.ListenAndServe(*addr, mux); err != nil {
		slog.Error("webhook-demo exited", "err", err)
		os.Exit(1)
	}
}
