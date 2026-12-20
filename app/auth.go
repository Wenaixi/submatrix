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
	"regexp"
	"runtime"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// AuthFileName 是凭据文件名，与 config.yaml 同目录。
const AuthFileName = "auth.json"

// InitialPasswordFileName 是首次启动时存放初始明文密码的文件名。
// 与 auth.json 同目录，权限 0600。
//
// 为什么不打日志：本项目日志同时写文件，且 /api/logs 只凭 api-key 即可读取，
// 而 api-key 会明文进入订阅产物。把密码写进日志等于把它交给每一个订阅使用者。
const InitialPasswordFileName = "auth-initial-password.txt"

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
//
// 解析失败时返回错误而不静默重建：静默重建会掩盖磁盘或权限问题，
// 且让用户以为数据还在（见 ensureAuth 的注释与规格 4.4 节）。
// 恢复方式是删除 auth.json 后重启。
//
// 与损坏文件的关系：Save 已改为原子写（临时文件 + rename），
// 正常写入不会再产生截断文件；若仍读到损坏内容，说明来自更早的版本
// 或外部改动，此时应当报错而非自动覆盖——留给用户判断。
func LoadAuth(dir string) (*AuthConfig, error) {
	path := filepath.Join(dir, AuthFileName)
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	tightenAuthFilePermissions(path)
	var a AuthConfig
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, fmt.Errorf("auth.json 解析失败: %w", err)
	}
	if a.Username == "" || a.PasswordHash == "" || a.SessionSecret == "" {
		return nil, errors.New("auth.json 缺少必要字段")
	}
	return &a, nil
}

// authFilePermTooOpen 判断权限位是否允许 group/other 读写。
// 0600 及更严（如 0400）视为安全。
func authFilePermTooOpen(mode os.FileMode) bool {
	return mode.Perm()&0o077 != 0
}

// tightenAuthFilePermissions 在载入时 best-effort 校正 auth.json 的权限。
//
// 文件里同时含 password_hash 与 session_secret：签名密钥一旦可读，
// 同机用户即可伪造管理员会话，而不只是拿哈希做离线爆破。
// Save 每次写盘都钉 0600，但旧版本、手工拷贝、备份恢复或外部工具
// 都可能留下更宽的权限，而载入路径此前只读内容、要等下一次 Save 才自愈。
//
// 失败只告警不阻断：权限问题不该让服务起不来，但它必须留痕。
// Windows 直接跳过：其 ACL 语义与 POSIX mode 不对应，Chmod 只切只读位，
// 按 mode 判定会在每次启动时误报。
func tightenAuthFilePermissions(path string) {
	if runtime.GOOS == "windows" {
		return
	}
	info, err := os.Stat(path)
	if err != nil || !authFilePermTooOpen(info.Mode()) {
		return
	}
	old := info.Mode().Perm()
	if err := os.Chmod(path, 0o600); err != nil {
		slog.Warn("auth.json 权限过宽且收紧失败", "path", path, "mode", old, "err", err)
		return
	}
	slog.Warn("auth.json 权限过宽，已收紧为 0600", "path", path, "old_mode", old)
}

// Save 把凭据写回 dir，权限固定 0600。
//
// 【2026-11-26 加固】改用「临时文件 + 重命名」原子写。
// 原先直接 os.WriteFile：写到一半（磁盘满 / 进程被杀 / Windows 文件锁）会留下
// 截断的 JSON；下次启动 LoadAuth 返回「解析失败」而非「文件不存在」，
// ensureAuth 走报错分支直接拒绝启动 —— 服务再也起不来，且没有自愈路径。
// 重命名在同一文件系统内是原子的，因此磁盘上要么是旧内容，要么是完整新内容。
func (a *AuthConfig) Save(dir string) error {
	raw, err := json.MarshalIndent(a, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化凭据失败: %w", err)
	}
	path := filepath.Join(dir, AuthFileName)
	if err := writeFileAtomic(path, raw, 0o600); err != nil {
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
	// 拒绝采样：256 不是 62 的整数倍，直接取模会让前 8 个字符的概率高 25%。
	// 上限 248 = 256 - 256%62，落在 [248,255] 的字节重取。
	const limit = 256 - 256%len(charset)
	out := make([]byte, n)
	for i := range out {
		for {
			b, err := randomBytes(1)
			if err != nil {
				return "", err
			}
			if int(b[0]) >= limit {
				continue
			}
			out[i] = charset[int(b[0])%len(charset)]
			break
		}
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

// saveInitialPassword 把初始凭据写到独立文件，供运维人员首次登录使用。
// 内容包含用户名、密码与使用提示。
func saveInitialPassword(dir, username, password string) error {
	content := fmt.Sprintf(`初始管理账号（仅用于首次登录）

用户名: %s
密码:   %s

登录后请在初始化页面设置自己的账号密码。
设置完成后本文件会被自动删除；也可手动删除。
`, username, password)
	path := filepath.Join(dir, InitialPasswordFileName)
	// r8appweb-5：走已有 writeFileAtomic（含 Sync+Chmod+Rename），
	// 不再 os.WriteFile + 独立 Chmod 两步——原子写保证半截文件不留、
	// 权限在 rename 前已钉死 0o600，无「写完未 chmod」窗口。
	if err := writeFileAtomic(path, []byte(content), 0o600); err != nil {
		return fmt.Errorf("写入初始密码文件失败: %w", err)
	}
	return nil
}

// RemoveInitialPassword 删除初始密码文件。初始化成功后调用。
// 文件不存在不算错误：可能已被运维人员手动删除。
func RemoveInitialPassword(dir string) error {
	err := os.Remove(filepath.Join(dir, InitialPasswordFileName))
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("删除初始密码文件失败: %w", err)
	}
	return nil
}

// ensureAuth 在服务启动时准备凭据。
//
// 三种情况：
//   - auth.json 不存在：首次启动，生成随机凭据、落盘，
//     并把明文密码写入独立文件（不入日志，理由见 InitialPasswordFileName）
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
	// 先写初始密码文件，成功后再落盘 auth.json。
	// 顺序不能反：若先落盘 auth.json 而密码文件写失败，
	// 下次启动会读到 auth.json 走「已存在」分支，跳过生成，
	// 导致密码从未交付、也永远不会再生成——用户被永久锁在门外。
	if err := saveInitialPassword(dir, fresh.Username, password); err != nil {
		return fmt.Errorf("写入初始密码文件失败，已中止初始化（auth.json 未落盘）: %w", err)
	}
	if err := fresh.Save(dir); err != nil {
		// auth.json 写失败：把已写出的密码文件删掉，避免留下一个
		// 指向不存在凭据的孤立文件。
		_ = RemoveInitialPassword(dir)
		return fmt.Errorf("保存 auth.json 失败，已回滚初始密码文件: %w", err)
	}
	app.authMu.Lock()
	app.auth = fresh
	app.authMu.Unlock()

	slog.Warn("已生成初始管理账号，密码已写入独立文件（不进日志）",
		"用户名", fresh.Username,
		"密码文件", filepath.Join(dir, InitialPasswordFileName),
		"提示", "登录后请在初始化页面修改，完成后该文件会自动删除")
	return nil
}

// currentAuth 返回当前凭据，nil 表示尚未初始化或加载失败。
// 每次请求都现读，避免闭包捕获旧值导致改密码后旧会话仍生效。
func (app *App) currentAuth() *AuthConfig {
	app.authMu.RLock()
	defer app.authMu.RUnlock()
	return app.auth
}

// setupUsernamePattern 限定用户名的字符集与长度。
// 首尾不允许出现特殊组合，避免后续用作日志字段或展示时产生歧义。
var setupUsernamePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{3,32}$`)

// MinPasswordLength 是最短密码长度。
//
// APPWEB-16：8 位对可在线尝试的管理入口偏弱，提到 12。
// 这是纯下限校验，不强制复杂度；上限交给 bcrypt 的 72 字节截断语义。
const MinPasswordLength = 12

// WithNewCredentials 产出一份应用了「改用户名 + 重设密码 + 置 initialized」的新凭据副本。
// 密码重设会轮换 session_secret，因此旧会话在替换生效后自然失效。
//
// 【2026-11-26 重构】原 UpdateCredentials 直接原地改写接收者字段，
// 而 currentAuth() 返回的是共享指针，登录与会话校验正在并发读同一对象——
// 属真实数据竞争（-race 必报）。且 Save 失败时内存已是新密码、磁盘仍是旧值，
// 进程会带着「当前能登录、重启后登不上」的分裂状态继续跑。
// 现在本方法只在副本上改、不碰任何共享状态，由调用方 Save 成功后整体替换。
func (a *AuthConfig) WithNewCredentials(username, password string) (*AuthConfig, error) {
	if !setupUsernamePattern.MatchString(username) {
		return nil, errors.New("用户名只能包含字母、数字、下划线、连字符，长度 3-32")
	}
	if len(password) < MinPasswordLength {
		return nil, fmt.Errorf("密码长度至少 %d 位", MinPasswordLength)
	}

	next := *a // 值拷贝：字段全是标量与 time.Time，无指针需深拷贝
	next.Username = username

	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcryptCost)
	if err != nil {
		return nil, fmt.Errorf("生成密码哈希失败: %w", err)
	}
	secret, err := randomBytes(32)
	if err != nil {
		return nil, err
	}
	next.PasswordHash = string(hash)
	next.SessionSecret = hex.EncodeToString(secret)
	next.Initialized = true
	next.UpdatedAt = time.Now().UTC()
	return &next, nil
}

// RotateSessionSecret 产出一份轮换了会话密钥的新凭据副本，
// 令该凭据此前签发的全部会话立即失效。
//
// 登出必须调用它：无状态 HMAC 会话没有服务端会话表，
// 不轮换密钥的话「退出登录」只是浏览器丢掉了 Cookie，
// 被窃取的 Cookie 在 MaxAge（7 天）内依然完全可用。
func (a *AuthConfig) RotateSessionSecret() (*AuthConfig, error) {
	secret, err := randomBytes(32)
	if err != nil {
		return nil, err
	}
	next := *a
	next.SessionSecret = hex.EncodeToString(secret)
	next.UpdatedAt = time.Now().UTC()
	return &next, nil
}
