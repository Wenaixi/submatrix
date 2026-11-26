package app

// 本文件承载管理面板的凭据模型：密码哈希、会话签名密钥与 auth.json 的持久化。
//
// 为什么不复用 config.yaml 的 api-key：那个值的职责是「机器凭据」——
// 它会写进订阅产物、出现在客户端 URL 里，天然会外泄。用它同时管理网页登录，
// 意味着任何人拿到订阅文件就拿到了管理面板的钥匙。两者必须分开。

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// AuthFileName 是凭据文件名，与 config.yaml 同目录。
const AuthFileName = "auth.json"

// bcryptCost 取 12：单次校验约 200-400ms，对登录接口足够慢，
// 对正常的每秒几次请求又不至于拖垮服务。
const bcryptCost = 12

// AuthConfig 是 auth.json 的完整结构。
type AuthConfig struct {
	Username      string    `json:"username"`
	PasswordHash  string    `json:"password_hash"`
	SessionSecret string    `json:"session_secret"`
	Initialized   bool      `json:"initialized"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// LoadAuth 从 dir 读取 auth.json。
// 文件不存在时返回 (nil, os.ErrNotExist)，调用方据此判断是否首次启动。
func LoadAuth(dir string) (*AuthConfig, error) {
	path := filepath.Join(dir, AuthFileName)
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var a AuthConfig
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, fmt.Errorf("auth.json 解析失败: %w", err)
	}
	if a.Username == "" || a.PasswordHash == "" || a.SessionSecret == "" {
		return nil, errors.New("auth.json 缺少必要字段")
	}
	return &a, nil
}

// Save 把凭据写回 dir，权限固定 0600。
func (a *AuthConfig) Save(dir string) error {
	raw, err := json.MarshalIndent(a, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化凭据失败: %w", err)
	}
	path := filepath.Join(dir, AuthFileName)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		return fmt.Errorf("写入 auth.json 失败: %w", err)
	}
	// WriteFile 对已存在的文件不改权限，显式校正一次。
	if err := os.Chmod(path, 0o600); err != nil {
		return fmt.Errorf("校正 auth.json 权限失败: %w", err)
	}
	return nil
}

// NewRandomAuth 生成一套全新的随机凭据，并返回明文密码（仅此一次可得）。
func NewRandomAuth() (*AuthConfig, string, error) {
	username, err := randomUsername()
	if err != nil {
		return nil, "", err
	}
	password, err := randomPassword(16)
	if err != nil {
		return nil, "", err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcryptCost)
	if err != nil {
		return nil, "", fmt.Errorf("生成密码哈希失败: %w", err)
	}
	secret, err := randomBytes(32)
	if err != nil {
		return nil, "", err
	}
	now := time.Now().UTC()
	return &AuthConfig{
		Username:      username,
		PasswordHash:  string(hash),
		SessionSecret: hex.EncodeToString(secret),
		Initialized:   false,
		CreatedAt:     now,
		UpdatedAt:     now,
	}, password, nil
}

// VerifyPassword 校验明文密码是否匹配。比对由 bcrypt 内部完成，
// 其比较过程对长度差异不额外泄露信息。
func (a *AuthConfig) VerifyPassword(plain string) bool {
	return bcrypt.CompareHashAndPassword([]byte(a.PasswordHash), []byte(plain)) == nil
}

// SetPassword 更新密码哈希并轮换会话密钥。
// 轮换密钥会让所有已签发的会话立即失效——改密码后必须重新登录，这是预期行为。
func (a *AuthConfig) SetPassword(plain string) error {
	hash, err := bcrypt.GenerateFromPassword([]byte(plain), bcryptCost)
	if err != nil {
		return fmt.Errorf("生成密码哈希失败: %w", err)
	}
	secret, err := randomBytes(32)
	if err != nil {
		return err
	}
	a.PasswordHash = string(hash)
	a.SessionSecret = hex.EncodeToString(secret)
	a.UpdatedAt = time.Now().UTC()
	return nil
}

// randomUsername 生成 user-XXXX 形式的初始用户名。
func randomUsername() (string, error) {
	b, err := randomBytes(2)
	if err != nil {
		return "", err
	}
	return "user-" + hex.EncodeToString(b), nil
}

// randomPassword 生成指定长度的字母数字混合密码。
// 用 crypto/rand 而非 math/rand：初始密码是唯一交付凭据，不可预测。
func randomPassword(n int) (string, error) {
	const charset = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	out := make([]byte, n)
	for i := range out {
		b, err := randomBytes(1)
		if err != nil {
			return "", err
		}
		out[i] = charset[int(b[0])%len(charset)]
	}
	return string(out), nil
}

// randomBytes 返回 n 个加密安全随机字节。
func randomBytes(n int) ([]byte, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return nil, fmt.Errorf("生成随机数失败: %w", err)
	}
	return b, nil
}

// SessionMaxAge 是会话 Cookie 的有效期，单位秒（7 天）。
const SessionMaxAge = 604800

// SessionCookieName 是会话 Cookie 的键名。
const SessionCookieName = "scp_session"

// sessionPayload 是 Cookie 里签名保护的内容。
type sessionPayload struct {
	User string `json:"u"`
	Exp  int64  `json:"exp"`
}

// IssueSession 签发一个签名会话，返回 Cookie 值与有效期秒数。
func (a *AuthConfig) IssueSession(username string) (string, int, error) {
	payload := sessionPayload{
		User: username,
		Exp:  time.Now().Add(SessionMaxAge * time.Second).Unix(),
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", 0, fmt.Errorf("序列化会话失败: %w", err)
	}
	payloadB64 := base64.RawURLEncoding.EncodeToString(raw)
	sig := a.sign(payloadB64)
	return payloadB64 + "." + sig, SessionMaxAge, nil
}

// VerifySession 校验 Cookie 值，返回其中的用户名与是否有效。
// 任何一处不匹配都返回 false，不区分失败原因（避免给攻击者提供侧信道）。
func (a *AuthConfig) VerifySession(cookieValue string) (string, bool) {
	parts := strings.Split(cookieValue, ".")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", false
	}
	payloadB64, providedSig := parts[0], parts[1]

	expectedSig := a.sign(payloadB64)
	// hmac.Equal 是常数时间比较；普通 == 会因提前返回而泄露前缀匹配长度。
	if !hmac.Equal([]byte(providedSig), []byte(expectedSig)) {
		return "", false
	}

	raw, err := base64.RawURLEncoding.DecodeString(payloadB64)
	if err != nil {
		return "", false
	}
	var p sessionPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return "", false
	}
	if p.Exp < time.Now().Unix() {
		return "", false
	}
	// 用户名与当前凭据不一致即失效，因此改名等同于强制全体下线。
	if p.User != a.Username {
		return "", false
	}
	return p.User, true
}

// sign 用 session_secret 对 payload 做 HMAC-SHA256，返回十六进制签名。
func (a *AuthConfig) sign(payloadB64 string) string {
	mac := hmac.New(sha256.New, []byte(a.SessionSecret))
	mac.Write([]byte(payloadB64))
	return hex.EncodeToString(mac.Sum(nil))
}

// ensureAuth 在服务启动时准备凭据。
//
// 三种情况：
//   - auth.json 不存在：首次启动，生成随机凭据、落盘、把明文密码打到日志（仅此一次）
//   - auth.json 存在且可解析：直接加载
//   - auth.json 存在但损坏：返回错误，不静默重建
//
// 第三种刻意不重建：静默重建会掩盖磁盘或权限问题，且让用户以为数据还在。
// 恢复方式是手动删除 auth.json 后重启（见规格 4.4 节）。
func (app *App) ensureAuth() error {
	dir := filepath.Dir(app.configPath)
	a, err := LoadAuth(dir)
	if err == nil {
		app.authMu.Lock()
		app.auth = a
		app.authMu.Unlock()
		return nil
	}
	if !os.IsNotExist(err) {
		slog.Error("auth.json 读取失败，管理面板将不可用",
			"err", err,
			"恢复方式", "删除该文件后重启服务，会重新生成初始账号密码")
		return err
	}

	fresh, password, err := NewRandomAuth()
	if err != nil {
		return fmt.Errorf("生成初始凭据失败: %w", err)
	}
	if err := fresh.Save(dir); err != nil {
		return err
	}
	app.authMu.Lock()
	app.auth = fresh
	app.authMu.Unlock()

	slog.Warn("已生成初始管理账号，请登录后立即修改",
		"用户名", fresh.Username,
		"密码", password,
		"提示", "此密码只显示这一次，请立即保存")
	return nil
}

// currentAuth 返回当前凭据，nil 表示尚未初始化或加载失败。
// 每次请求都现读，避免闭包捕获旧值导致改密码后旧会话仍生效。
func (app *App) currentAuth() *AuthConfig {
	app.authMu.RLock()
	defer app.authMu.RUnlock()
	return app.auth
}
