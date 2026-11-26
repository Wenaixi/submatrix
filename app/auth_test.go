package app

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestNewRandomAuthGeneratesDistinctCredentials(t *testing.T) {
	a1, pwd1, err := NewRandomAuth()
	if err != nil {
		t.Fatalf("NewRandomAuth 失败: %v", err)
	}
	a2, pwd2, err := NewRandomAuth()
	if err != nil {
		t.Fatalf("NewRandomAuth 失败: %v", err)
	}
	if a1.Username == a2.Username {
		t.Errorf("两次生成的用户名相同: %s", a1.Username)
	}
	if pwd1 == pwd2 {
		t.Errorf("两次生成的密码相同: %s", pwd1)
	}
	if len(pwd1) != 16 {
		t.Errorf("密码长度应为 16，实际 %d", len(pwd1))
	}
	if a1.Initialized {
		t.Errorf("新生成的凭据 initialized 应为 false")
	}
	if a1.SessionSecret == "" {
		t.Errorf("SessionSecret 不应为空")
	}
	if !a1.VerifyPassword(pwd1) {
		t.Errorf("生成时返回的明文密码应能通过校验")
	}
	if a1.VerifyPassword(pwd1 + "x") {
		t.Errorf("错误密码不应通过校验")
	}
}

func TestAuthSaveAndLoadRoundTrip(t *testing.T) {
	dir := t.TempDir()
	a, pwd, err := NewRandomAuth()
	if err != nil {
		t.Fatalf("NewRandomAuth 失败: %v", err)
	}
	if err := a.Save(dir); err != nil {
		t.Fatalf("Save 失败: %v", err)
	}

	loaded, err := LoadAuth(dir)
	if err != nil {
		t.Fatalf("LoadAuth 失败: %v", err)
	}
	if loaded.Username != a.Username {
		t.Errorf("用户名不一致: %q vs %q", loaded.Username, a.Username)
	}
	if loaded.SessionSecret != a.SessionSecret {
		t.Errorf("SessionSecret 不一致")
	}
	if !loaded.VerifyPassword(pwd) {
		t.Errorf("重新加载后密码应仍能校验通过")
	}

	info, err := os.Stat(filepath.Join(dir, AuthFileName))
	if err != nil {
		t.Fatalf("auth.json 未生成: %v", err)
	}
	// Windows 不实现 POSIX 权限位，os.Chmod 在 NTFS 上无效，
	// 实测恒得 0666，故只在类 Unix 系统上校验。
	// 真实部署是 Linux，这条断言在那里才有意义。
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("auth.json 权限应为 0600，实际 %v", info.Mode().Perm())
	}
}

func TestLoadAuthMissingFile(t *testing.T) {
	dir := t.TempDir()
	_, err := LoadAuth(dir)
	if !os.IsNotExist(err) {
		t.Errorf("文件不存在时应返回 os.ErrNotExist，实际 %v", err)
	}
}

func TestAuthPasswordNotStoredInPlaintext(t *testing.T) {
	a, pwd, err := NewRandomAuth()
	if err != nil {
		t.Fatalf("NewRandomAuth 失败: %v", err)
	}
	if a.PasswordHash == pwd {
		t.Errorf("PasswordHash 不能等于明文密码")
	}
	if len(a.PasswordHash) < 50 {
		t.Errorf("bcrypt 哈希长度异常: %d", len(a.PasswordHash))
	}
}

func TestIssueAndVerifySession(t *testing.T) {
	a, _, err := NewRandomAuth()
	if err != nil {
		t.Fatalf("NewRandomAuth 失败: %v", err)
	}
	cookie, maxAge, err := a.IssueSession(a.Username)
	if err != nil {
		t.Fatalf("IssueSession 失败: %v", err)
	}
	if maxAge != SessionMaxAge {
		t.Errorf("有效期应为 %d，实际 %d", SessionMaxAge, maxAge)
	}
	user, ok := a.VerifySession(cookie)
	if !ok {
		t.Fatalf("刚签发的会话应有效")
	}
	if user != a.Username {
		t.Errorf("用户名不一致: %q vs %q", user, a.Username)
	}
}

func TestSessionRejectsTamperedPayload(t *testing.T) {
	a, _, err := NewRandomAuth()
	if err != nil {
		t.Fatalf("NewRandomAuth 失败: %v", err)
	}
	cookie, _, err := a.IssueSession(a.Username)
	if err != nil {
		t.Fatalf("IssueSession 失败: %v", err)
	}
	// 篡改 payload 段（把用户名首字符换掉），签名应不再匹配
	tampered := "X" + cookie[1:]
	if _, ok := a.VerifySession(tampered); ok {
		t.Errorf("篡改后的会话不应通过校验")
	}
}

func TestSessionRejectedAfterSecretRotation(t *testing.T) {
	a, pwd, err := NewRandomAuth()
	if err != nil {
		t.Fatalf("NewRandomAuth 失败: %v", err)
	}
	cookie, _, err := a.IssueSession(a.Username)
	if err != nil {
		t.Fatalf("IssueSession 失败: %v", err)
	}
	if err := a.SetPassword(pwd); err != nil {
		t.Fatalf("SetPassword 失败: %v", err)
	}
	if _, ok := a.VerifySession(cookie); ok {
		t.Errorf("改密码后旧会话必须失效（session_secret 已轮换）")
	}
}

func TestSessionRejectedAfterUsernameChange(t *testing.T) {
	a, _, err := NewRandomAuth()
	if err != nil {
		t.Fatalf("NewRandomAuth 失败: %v", err)
	}
	cookie, _, err := a.IssueSession(a.Username)
	if err != nil {
		t.Fatalf("IssueSession 失败: %v", err)
	}
	a.Username = "someone-else"
	if _, ok := a.VerifySession(cookie); ok {
		t.Errorf("用户名变更后旧会话必须失效")
	}
}

func TestVerifySessionRejectsMalformed(t *testing.T) {
	a, _, err := NewRandomAuth()
	if err != nil {
		t.Fatalf("NewRandomAuth 失败: %v", err)
	}
	for _, bad := range []string{"", "onlyonepart", "a.b.c", "...."} {
		if _, ok := a.VerifySession(bad); ok {
			t.Errorf("畸形会话值 %q 不应通过校验", bad)
		}
	}
}
func TestEnsureAuthCreatesOnFirstRun(t *testing.T) {
	dir := t.TempDir()
	app := &App{configPath: filepath.Join(dir, "config.yaml")}
	if err := app.ensureAuth(); err != nil {
		t.Fatalf("ensureAuth 失败: %v", err)
	}
	got := app.currentAuth()
	if got == nil {
		t.Fatalf("首次启动后 currentAuth 不应为 nil")
	}
	if got.Initialized {
		t.Errorf("首次启动 initialized 应为 false")
	}
	if _, err := os.Stat(filepath.Join(dir, AuthFileName)); err != nil {
		t.Errorf("auth.json 应已落盘: %v", err)
	}
}

func TestEnsureAuthLoadsExisting(t *testing.T) {
	dir := t.TempDir()
	app := &App{configPath: filepath.Join(dir, "config.yaml")}
	if err := app.ensureAuth(); err != nil {
		t.Fatalf("首次 ensureAuth 失败: %v", err)
	}
	first := app.currentAuth().Username

	app2 := &App{configPath: filepath.Join(dir, "config.yaml")}
	if err := app2.ensureAuth(); err != nil {
		t.Fatalf("二次 ensureAuth 失败: %v", err)
	}
	if app2.currentAuth().Username != first {
		t.Errorf("二次启动应加载已有凭据，而非重建")
	}
}

func TestEnsureAuthDoesNotRebuildOnCorruptFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, AuthFileName), []byte("{坏掉的 json"), 0o600); err != nil {
		t.Fatalf("写坏文件失败: %v", err)
	}
	app := &App{configPath: filepath.Join(dir, "config.yaml")}
	if err := app.ensureAuth(); err == nil {
		t.Errorf("auth.json 损坏时应返回错误，而不是静默重建")
	}
	if app.currentAuth() != nil {
		t.Errorf("损坏时不应持有任何凭据")
	}
}

func TestEnsureAuthWritesInitialPasswordFile(t *testing.T) {
	dir := t.TempDir()
	app := &App{configPath: filepath.Join(dir, "config.yaml")}
	if err := app.ensureAuth(); err != nil {
		t.Fatalf("ensureAuth 失败: %v", err)
	}

	path := filepath.Join(dir, InitialPasswordFileName)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("初始密码文件应已生成: %v", err)
	}
	content := string(raw)
	username := app.currentAuth().Username
	if !strings.Contains(content, username) {
		t.Errorf("文件中应含用户名 %q", username)
	}
	// 文件里必须含一个能通过校验的密码：从内容里取出密码行再验一次。
	var pwd string
	for _, line := range strings.Split(content, "\n") {
		if strings.HasPrefix(line, "密码:") {
			pwd = strings.TrimSpace(strings.TrimPrefix(line, "密码:"))
		}
	}
	if pwd == "" {
		t.Fatalf("文件中未找到密码行")
	}
	if !app.currentAuth().VerifyPassword(pwd) {
		t.Errorf("文件中的密码应能通过校验")
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat 失败: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("初始密码文件权限应为 0600，实际 %v", info.Mode().Perm())
	}
}

func TestRemoveInitialPasswordIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	// 文件不存在时也不应报错
	if err := RemoveInitialPassword(dir); err != nil {
		t.Errorf("文件不存在时不应报错: %v", err)
	}
	// 建了再删
	if err := os.WriteFile(filepath.Join(dir, InitialPasswordFileName), []byte("x"), 0o600); err != nil {
		t.Fatalf("准备文件失败: %v", err)
	}
	if err := RemoveInitialPassword(dir); err != nil {
		t.Errorf("删除应成功: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, InitialPasswordFileName)); !os.IsNotExist(err) {
		t.Errorf("删除后文件不应存在")
	}
}

func TestEnsureAuthDoesNotLeaveOrphanedCredentials(t *testing.T) {
	dir := t.TempDir()
	app := &App{configPath: filepath.Join(dir, "config.yaml")}
	if err := app.ensureAuth(); err != nil {
		t.Fatalf("ensureAuth 失败: %v", err)
	}
	// 正常情况下两个文件都在
	if _, err := os.Stat(filepath.Join(dir, AuthFileName)); err != nil {
		t.Errorf("auth.json 应存在: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, InitialPasswordFileName)); err != nil {
		t.Errorf("初始密码文件应存在: %v", err)
	}
	// 且内存里的凭据与 auth.json 一致（证明赋值发生在两次落盘之后）
	loaded, err := LoadAuth(dir)
	if err != nil {
		t.Fatalf("LoadAuth 失败: %v", err)
	}
	if loaded.SessionSecret != app.currentAuth().SessionSecret {
		t.Errorf("内存与磁盘的 session_secret 应一致")
	}
}

// TestVerifySessionRejectsExpired 锁定会话过期拒绝。
//
// 这是 FINDINGS.md 指出的 P0 覆盖缺口：现有测试都是「刚签发就验」，
// 永远走不到 `p.Exp < now` 那条分支，因此把该分支整段删掉测试照样全绿。
//
// 构造方式：直接篡改 payload 里的 exp 再重新签名（用凭据自己的 secret），
// 这样签名校验能通过，唯一能拒绝它的就是过期判定本身。
func TestVerifySessionRejectsExpired(t *testing.T) {
	a := &AuthConfig{
		Username:      "tester",
		PasswordHash:  "x",
		SessionSecret: "0123456789abcdef0123456789abcdef",
	}

	// 先确认正常会话可用
	valid, _, err := a.IssueSession(a.Username)
	if err != nil {
		t.Fatalf("IssueSession 失败: %v", err)
	}
	if _, ok := a.VerifySession(valid); !ok {
		t.Fatal("刚签发的会话应当有效")
	}

	// 构造一个签名正确但已过期的会话
	past := sessionPayload{User: a.Username, Exp: time.Now().Add(-time.Hour).Unix()}
	raw, err := json.Marshal(past)
	if err != nil {
		t.Fatalf("序列化失败: %v", err)
	}
	payloadB64 := base64.RawURLEncoding.EncodeToString(raw)
	cookie := payloadB64 + "." + a.sign(payloadB64)

	if _, ok := a.VerifySession(cookie); ok {
		t.Fatal("已过期的会话（签名正确）必须被拒绝，否则过期机制形同虚设")
	}
}

// TestVerifySessionRejectsOtherUsername 锁定改名即全下线。
//
// payload 里的用户名与当前凭据不一致即失效。这是「改名等同于强制全体下线」
// 的实现方式，此前无测试覆盖。
func TestVerifySessionRejectsOtherUsername(t *testing.T) {
	a := &AuthConfig{
		Username:      "tester",
		PasswordHash:  "x",
		SessionSecret: "0123456789abcdef0123456789abcdef",
	}

	p := sessionPayload{User: "someone-else", Exp: time.Now().Add(time.Hour).Unix()}
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatalf("序列化失败: %v", err)
	}
	payloadB64 := base64.RawURLEncoding.EncodeToString(raw)
	cookie := payloadB64 + "." + a.sign(payloadB64)

	if _, ok := a.VerifySession(cookie); ok {
		t.Fatal("用户名与会话不一致时必须拒绝")
	}
}

// TestVerifySessionRejectsTamperedSignature 锁定签名篡改。
func TestVerifySessionRejectsTamperedSignature(t *testing.T) {
	a := &AuthConfig{
		Username:      "tester",
		PasswordHash:  "x",
		SessionSecret: "0123456789abcdef0123456789abcdef",
	}

	valid, _, err := a.IssueSession(a.Username)
	if err != nil {
		t.Fatalf("IssueSession 失败: %v", err)
	}

	// 翻转签名最后一个字符
	parts := strings.SplitN(valid, ".", 2)
	sig := []byte(parts[1])
	if sig[len(sig)-1] == 'a' {
		sig[len(sig)-1] = 'b'
	} else {
		sig[len(sig)-1] = 'a'
	}
	tampered := parts[0] + "." + string(sig)

	if _, ok := a.VerifySession(tampered); ok {
		t.Fatal("签名被篡改的会话必须拒绝")
	}
}
