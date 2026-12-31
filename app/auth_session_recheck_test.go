package app

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
	"github.com/gin-gonic/gin"
)

// rotateOnReadBody 在请求体第一次被读取时，把 app.auth 换成一份轮换过
// session_secret 的副本。
//
// 为什么要这样构造：handleSetup 与 handleChangePassword 都在锁外用快照 a
// 校验会话、在 ShouldBindJSON 之后才取 authMu、改用 app.auth 的当前快照 cur。
// 把轮换放在 Read 里，恰好落在「锁外校验已通过、锁还没拿到」之间——这就是
// 并发登出/改密造成的 TOCTOU 窗口的确定性复现，不依赖 sleep 或调度运气。
// 没有锁内会话复检时，handler 会凭已作废的 Cookie 继续写凭据；有了它必须 401。
type rotateOnReadBody struct {
	app     *App
	rotated *AuthConfig
	payload string
	done    bool
}

func (b *rotateOnReadBody) Read(p []byte) (int, error) {
	if !b.done {
		b.done = true
		b.app.authMu.Lock()
		b.app.auth = b.rotated
		b.app.authMu.Unlock()
	}
	if b.payload == "" {
		return 0, io.EOF
	}
	n := copy(p, b.payload)
	b.payload = b.payload[n:]
	return n, nil
}

// TestSetupRejectsSessionInvalidatedBeforeLock 锁定初始化流程的锁内会话复检。
//
// 场景：Cookie 对 handler 入口的快照 a 有效；在 ShouldBindJSON 读体那一刻，
// 模拟并发登出或改密轮换 session_secret，app.auth 被换成新密钥的副本。
// 期望：锁内复检发现 Cookie 对 cur 已无效 → 401，且绝不会把账号改成新名字。
// 先能红：删掉 handleSetup 里 verifySessionLocked 之后的 !sessionOK 分支，
// 请求会通过（cur.Initialized 仍为 false）并返回 200，账号被改成 loser99。
func TestSetupRejectsSessionInvalidatedBeforeLock(t *testing.T) {
	restoreConfigForTest(t)
	app, _ := middlewareTestApp(t)
	config.Store(&config.Config{APIKey: "k"})

	cur0 := app.currentAuth()
	if cur0.Initialized {
		t.Fatal("前置：凭据应为未初始化")
	}
	beforeUsername := cur0.Username
	token, _, err := cur0.IssueSession(cur0.Username)
	if err != nil {
		t.Fatal(err)
	}
	rotated, err := cur0.RotateSessionSecret()
	if err != nil {
		t.Fatal(err)
	}
	if rotated.Initialized {
		t.Fatal("前置：轮换只改会话密钥，不该翻初始化标记")
	}

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/api/auth/setup", app.handleSetup)
	body := &rotateOnReadBody{
		app:     app,
		rotated: rotated,
		payload: `{"username":"loser99","password":"loser-pass-123"}`,
	}
	req := httptest.NewRequest(http.MethodPost, "/api/auth/setup", body)
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(&http.Cookie{Name: SessionCookieName, Value: token})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusUnauthorized {
		t.Fatalf("锁内会话已被轮换作废，setup 必须 401；期望 401，实际 %d: %s", w.Code, w.Body.String())
	}
	if got := app.currentAuth(); got.Username != beforeUsername {
		t.Fatalf("已失效会话不得改写账号：期望保持 %q，实际 %q", beforeUsername, got.Username)
	}
	if !strings.Contains(w.Body.String(), "会话") {
		t.Fatalf("拒绝文案应说明会话失效，实际: %s", w.Body.String())
	}
}

// TestChangePasswordRejectsSessionInvalidatedBeforeLock 锁定改密流程的锁内会话复检。
//
// 场景同上：Cookie 在锁外校验通过，随后 session_secret 被轮换。
// 期望：401，且密码哈希不被改写（改密失败不得留下半完成状态）。
// 先能红：删掉 handleChangePassword 里 !sessionOK 分支后，cur.VerifyPassword
// 对旧密码仍然成立 → 返回 200 并写入新密码。
func TestChangePasswordRejectsSessionInvalidatedBeforeLock(t *testing.T) {
	restoreConfigForTest(t)
	app, _ := middlewareTestApp(t)
	config.Store(&config.Config{APIKey: "k"})

	cur0 := app.currentAuth()
	token, _, err := cur0.IssueSession(cur0.Username)
	if err != nil {
		t.Fatal(err)
	}
	rotated, err := cur0.RotateSessionSecret()
	if err != nil {
		t.Fatal(err)
	}
	hashBefore := rotated.PasswordHash

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/api/auth/change-password", app.handleChangePassword)
	body := &rotateOnReadBody{
		app:     app,
		rotated: rotated,
		payload: `{"oldPassword":"mid-12345678","newPassword":"new-pass-123456"}`,
	}
	req := httptest.NewRequest(http.MethodPost, "/api/auth/change-password", body)
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(&http.Cookie{Name: SessionCookieName, Value: token})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusUnauthorized {
		t.Fatalf("锁内会话已被轮换作废，改密必须 401；期望 401，实际 %d: %s", w.Code, w.Body.String())
	}
	if got := app.currentAuth(); got.PasswordHash != hashBefore {
		t.Fatal("已失效会话不得改写密码哈希")
	}
}
