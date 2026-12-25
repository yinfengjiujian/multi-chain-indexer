package api

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// AuthConfig 配置管理后台登录账号与 Token 有效期（零外部依赖）。
// AuthConfig configures admin login credentials and HMAC token lifetime without external dependencies.
type AuthConfig struct {
	// 管理员登录用户名。
	// Admin login username.
	Username string
	// 管理员登录密码。
	// Admin login password.
	Password string
	// HMAC-SHA256 签名密钥（留空时启动生成随机进程级密钥）。
	// HMAC signing secret (random if omitted).
	Secret string
	// Token 有效期（默认 24h）。
	// Bearer token lifetime.
	TTL time.Duration
}

// AuthManager 使用 HMAC-SHA256 签发并校验无状态 Bearer Token。
// AuthManager signs and verifies stateless HMAC-SHA256 bearer tokens for the admin API.
type AuthManager struct {
	// 期望登录用户名。
	// Configured username.
	username string
	// 期望登录密码。
	// Configured password.
	password string
	// 用于签名与验签的 HMAC 密钥字节。
	// HMAC secret bytes.
	secret []byte
	// Token 签发有效期。
	// Token lifetime duration.
	ttl time.Duration
}

// tokenClaims 描述签发给前端管理后台的 Token 载荷。
// tokenClaims represents the JSON payload embedded inside an issued bearer token.
type tokenClaims struct {
	// 用户名主体（subject）。
	// Authenticated username.
	Sub string `json:"sub"`
	// 过期时间戳（Unix 秒）。
	// Expiration timestamp in Unix seconds.
	Exp int64 `json:"exp"`
}

// NewAuthManager 构造 AuthManager；若未提供 Secret 则自动生成进程级随机密钥。
// NewAuthManager constructs an AuthManager, generating a random process-scoped secret when omitted.
func NewAuthManager(cfg AuthConfig) (*AuthManager, error) {
	if strings.TrimSpace(cfg.Username) == "" || cfg.Password == "" {
		return nil, fmt.Errorf("admin username and password must not be empty")
	}
	ttl := cfg.TTL
	if ttl <= 0 {
		ttl = 24 * time.Hour
	}
	var secret []byte
	if cfg.Secret != "" {
		secret = []byte(cfg.Secret)
	} else {
		secret = make([]byte, 32)
		if _, err := rand.Read(secret); err != nil {
			return nil, fmt.Errorf("generate auth secret: %w", err)
		}
	}
	return &AuthManager{
		username: cfg.Username,
		password: cfg.Password,
		secret:   secret,
		ttl:      ttl,
	}, nil
}

// Authenticate 使用常量时间比较校验账号与密码，防止时序攻击。
// Authenticate verifies username and password using constant-time comparisons.
func (a *AuthManager) Authenticate(username, password string) bool {
	userOK := subtle.ConstantTimeCompare([]byte(username), []byte(a.username)) == 1
	passOK := subtle.ConstantTimeCompare([]byte(password), []byte(a.password)) == 1
	return userOK && passOK
}

// IssueToken 为指定用户名签发带过期时间的 HMAC-SHA256 Token。
// IssueToken mints an expiring HMAC-SHA256 signed token for the given username.
func (a *AuthManager) IssueToken(username string) (string, int64, error) {
	exp := time.Now().Add(a.ttl).Unix()
	payload, err := json.Marshal(tokenClaims{Sub: username, Exp: exp})
	if err != nil {
		return "", 0, err
	}
	encoded := base64.RawURLEncoding.EncodeToString(payload)
	sig := a.sign(encoded)
	return encoded + "." + sig, exp, nil
}

// VerifyToken 校验 Token 签名与过期时间，合法时返回用户名。
// VerifyToken validates token signature and expiration, returning the subject username.
func (a *AuthManager) VerifyToken(token string) (string, bool) {
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return "", false
	}
	expected := a.sign(parts[0])
	if subtle.ConstantTimeCompare([]byte(parts[1]), []byte(expected)) != 1 {
		return "", false
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return "", false
	}
	var claims tokenClaims
	if err := json.Unmarshal(raw, &claims); err != nil {
		return "", false
	}
	if claims.Sub == "" || time.Now().Unix() > claims.Exp {
		return "", false
	}
	return claims.Sub, true
}

// sign 计算 base64url(HMAC-SHA256(data))。
// sign computes base64url-encoded HMAC-SHA256 over data.
func (a *AuthManager) sign(data string) string {
	mac := hmac.New(sha256.New, a.secret)
	_, _ = mac.Write([]byte(data))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// requireAuth 校验 Authorization: Bearer <token> 请求头。
// requireAuth enforces a valid Authorization: Bearer token before invoking next.
func (s *Server) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.auth == nil {
			next(w, r)
			return
		}
		header := strings.TrimSpace(r.Header.Get("Authorization"))
		if !strings.HasPrefix(header, "Bearer ") {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		token := strings.TrimSpace(strings.TrimPrefix(header, "Bearer "))
		if _, ok := s.auth.VerifyToken(token); !ok {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid or expired token"})
			return
		}
		next(w, r)
	}
}

// handleLogin 处理 POST /api/v1/auth/login，校验账号密码后返回 Bearer Token。
// handleLogin handles POST /api/v1/auth/login and issues a bearer token on valid credentials.
func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if s.auth == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "auth disabled"})
		return
	}
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json body"})
		return
	}
	if !s.auth.Authenticate(strings.TrimSpace(req.Username), req.Password) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "账号或密码错误"})
		return
	}
	token, exp, err := s.auth.IssueToken(strings.TrimSpace(req.Username))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal error"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"token":     token,
		"username":  strings.TrimSpace(req.Username),
		"expiresAt": exp,
	})
}

// handleMe 处理 GET /api/v1/auth/me，返回当前已登录用户名。
// handleMe handles GET /api/v1/auth/me and returns the authenticated username.
func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	header := strings.TrimSpace(r.Header.Get("Authorization"))
	token := strings.TrimSpace(strings.TrimPrefix(header, "Bearer "))
	username, ok := s.auth.VerifyToken(token)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"username": username})
}
