package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func newAuthTestApp(t *testing.T) (*App, string) {
	t.Helper()
	dir := t.TempDir()
	app := &App{configPath: filepath.Join(dir, "config.yaml")}
	if err := app.ensureAuth(); err != nil {
		t.Fatalf("ensureAuth 失败: %v", err)
	}
	return app, dir
}

func setupAuthRouter(app *App) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/api/auth/login", app.handleLogin)
	r.POST("/api/auth/logout", app.handleLogout)
	r.GET("/api/auth/status", app.handleAuthStatus)
	return r
}

func postJSON(router *gin.Engine, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	return w
}

func TestLoginSuccessReturnsSessionCookie(t *testing.T) {
	app, _ := newAuthTestApp(t)
	// 测试里不知道明文密码，直接设一个可控密码
	if err := app.currentAuth().SetPassword("testpass-123456"); err != nil {
		t.Fatalf("SetPassword 失败: %v", err)
	}
	router := setupAuthRouter(app)

	w := postJSON(router, "/api/auth/login",
		`{"username":"`+app.currentAuth().Username+`","password":"testpass-123456"}`)

	if w.Code != http.StatusOK {
		t.Fatalf("登录应返回 200，实际 %d: %s", w.Code, w.Body.String())
	}
	cookies := w.Result().Cookies()
	var session string
	for _, c := range cookies {
		if c.Name == SessionCookieName {
			session = c.Value
		}
	}
	if session == "" {
		t.Fatalf("响应未下发 %s Cookie", SessionCookieName)
	}
	_, ok := app.currentAuth().VerifySession(session)
	if !ok {
		t.Errorf("下发的会话应可通过校验")
	}
}

func TestLoginWrongPasswordReturns401(t *testing.T) {
	app, _ := newAuthTestApp(t)
	if err := app.currentAuth().SetPassword("rightpass-123"); err != nil {
		t.Fatalf("SetPassword 失败: %v", err)
	}
	router := setupAuthRouter(app)

	w := postJSON(router, "/api/auth/login",
		`{"username":"`+app.currentAuth().Username+`","password":"wrongpass-123"}`)

	if w.Code != http.StatusUnauthorized {
		t.Fatalf("错误密码应返回 401，实际 %d", w.Code)
	}
	var body map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	msg, _ := body["error"].(string)
	if !strings.Contains(msg, "用户名或密码错误") {
		t.Errorf("错误信息应统一为「用户名或密码错误」，实际 %q", msg)
	}
	if strings.Contains(msg, "密码错误，用户名") || strings.Contains(msg, "不存在") {
		t.Errorf("错误信息不得暴露是用户名还是密码错: %q", msg)
	}
}

func TestLoginUnknownUserReturnsSameMessage(t *testing.T) {
	app, _ := newAuthTestApp(t)
	if err := app.currentAuth().SetPassword("rightpass-123"); err != nil {
		t.Fatalf("SetPassword 失败: %v", err)
	}
	router := setupAuthRouter(app)

	w := postJSON(router, "/api/auth/login",
		`{"username":"nobody","password":"rightpass-123"}`)

	if w.Code != http.StatusUnauthorized {
		t.Fatalf("不存在的用户应返回 401，实际 %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "用户名或密码错误") {
		t.Errorf("应与密码错误返回同一条信息，实际 %s", w.Body.String())
	}
}

func TestLoginReportsNeedSetup(t *testing.T) {
	app, _ := newAuthTestApp(t)
	if err := app.currentAuth().SetPassword("setup-123456"); err != nil {
		t.Fatalf("SetPassword 失败: %v", err)
	}
	router := setupAuthRouter(app)

	w := postJSON(router, "/api/auth/login",
		`{"username":"`+app.currentAuth().Username+`","password":"setup-123456"}`)

	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("响应不是合法 JSON: %v", err)
	}
	if body["needSetup"] != true {
		t.Errorf("未初始化时 needSetup 应为 true，实际 %v", body["needSetup"])
	}
}

func TestAuthStatusWithoutSession(t *testing.T) {
	app, _ := newAuthTestApp(t)
	router := setupAuthRouter(app)

	req := httptest.NewRequest(http.MethodGet, "/api/auth/status", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("状态接口应始终 200，实际 %d", w.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("响应不是合法 JSON: %v", err)
	}
	if body["authenticated"] != false {
		t.Errorf("无会话时 authenticated 应为 false")
	}
}

func TestLogoutClearsCookie(t *testing.T) {
	app, _ := newAuthTestApp(t)
	if err := app.currentAuth().SetPassword("logout-123456"); err != nil {
		t.Fatalf("SetPassword 失败: %v", err)
	}
	router := setupAuthRouter(app)
	session := loginAndGetCookie(t, app, router, "logout-123456")

	// 【前置会话】C-27 加固后，登出要求持有效会话，否则就是零成本的踢人接口
	// （任何人循环调用即可让管理员永远登不进去）。所以这里必须先登录再登出，
	// 无会话直接登出的 401 分支见 TestLogoutWithoutSessionReturns401。
	w := postJSONWithCookie(router, "/api/auth/logout", `{}`, session)
	if w.Code != http.StatusOK {
		t.Fatalf("登出应返回 200，实际 %d", w.Code)
	}
	var cleared bool
	for _, c := range w.Result().Cookies() {
		if c.Name == SessionCookieName && c.MaxAge < 0 {
			cleared = true
		}
	}
	if !cleared {
		t.Errorf("登出应清除 %s Cookie（MaxAge 为负）", SessionCookieName)
	}
}

// TestLogoutWithoutSessionReturns401 守住 C-27 的安全属性：
// 无会话调用登出必须 401，且不得轮换会话密钥。
//
// 若这个测试失败（登出恒返回 200），说明登出退化成了匿名可调用的踢人接口——
// 任何能访问本服务的人循环调用即可让管理员永远无法保持登录。
func TestLogoutWithoutSessionReturns401(t *testing.T) {
	app, _ := newAuthTestApp(t)
	router := setupAuthRouter(app)

	before := app.currentAuth().SessionSecret

	w := postJSON(router, "/api/auth/logout", `{}`)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("无会话登出应返回 401，实际 %d", w.Code)
	}
	if app.currentAuth().SessionSecret != before {
		t.Error("无会话的登出请求不得轮换会话密钥")
	}
}

func authRouterWithSetup(app *App) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/api/auth/login", app.handleLogin)
	r.POST("/api/auth/setup", app.handleSetup)
	return r
}

func loginAndGetCookie(t *testing.T, app *App, router *gin.Engine, password string) string {
	t.Helper()
	w := postJSON(router, "/api/auth/login",
		`{"username":"`+app.currentAuth().Username+`","password":"`+password+`"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("登录失败 %d: %s", w.Code, w.Body.String())
	}
	for _, c := range w.Result().Cookies() {
		if c.Name == SessionCookieName {
			return c.Value
		}
	}
	t.Fatalf("未拿到会话 Cookie")
	return ""
}

func postJSONWithCookie(router *gin.Engine, path, body, session string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if session != "" {
		req.AddCookie(&http.Cookie{Name: SessionCookieName, Value: session})
	}
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	return w
}

func TestSetupRequiresSession(t *testing.T) {
	app, _ := newAuthTestApp(t)
	router := authRouterWithSetup(app)

	w := postJSON(router, "/api/auth/setup",
		`{"username":"newuser","password":"newpass-1234"}`)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("无会话应返回 401，实际 %d", w.Code)
	}
}

func TestSetupRejectsWeakPassword(t *testing.T) {
	app, _ := newAuthTestApp(t)
	if err := app.currentAuth().SetPassword("init-123456"); err != nil {
		t.Fatalf("SetPassword 失败: %v", err)
	}
	router := authRouterWithSetup(app)
	session := loginAndGetCookie(t, app, router, "init-123456")

	w := postJSONWithCookie(router, "/api/auth/setup",
		`{"username":"newuser","password":"short"}`, session)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("弱密码应返回 400，实际 %d", w.Code)
	}
}

func TestSetupRejectsBadUsername(t *testing.T) {
	app, _ := newAuthTestApp(t)
	if err := app.currentAuth().SetPassword("init-123456"); err != nil {
		t.Fatalf("SetPassword 失败: %v", err)
	}
	router := authRouterWithSetup(app)
	session := loginAndGetCookie(t, app, router, "init-123456")

	for _, bad := range []string{"ab", "带空格的 名字", "user@host", strings.Repeat("x", 33)} {
		w := postJSONWithCookie(router, "/api/auth/setup",
			`{"username":"`+bad+`","password":"newpass-1234"}`, session)
		if w.Code != http.StatusBadRequest {
			t.Errorf("非法用户名 %q 应返回 400，实际 %d", bad, w.Code)
		}
	}
}

func TestSetupSuccessRotatesSecretAndPersists(t *testing.T) {
	app, dir := newAuthTestApp(t)
	if err := app.currentAuth().SetPassword("init-123456"); err != nil {
		t.Fatalf("SetPassword 失败: %v", err)
	}
	if err := app.currentAuth().Save(dir); err != nil {
		t.Fatalf("Save 失败: %v", err)
	}
	router := authRouterWithSetup(app)
	oldSession := loginAndGetCookie(t, app, router, "init-123456")
	oldSecret := app.currentAuth().SessionSecret

	w := postJSONWithCookie(router, "/api/auth/setup",
		`{"username":"myuser","password":"brandnew-1234"}`, oldSession)
	if w.Code != http.StatusOK {
		t.Fatalf("初始化应成功，实际 %d: %s", w.Code, w.Body.String())
	}

	a := app.currentAuth()
	if a.Username != "myuser" {
		t.Errorf("用户名未更新: %q", a.Username)
	}
	if !a.Initialized {
		t.Errorf("初始化后 initialized 应为 true")
	}
	if a.SessionSecret == oldSecret {
		t.Errorf("初始化后 session_secret 必须轮换")
	}
	if _, ok := a.VerifySession(oldSession); ok {
		t.Errorf("初始化前的会话必须失效")
	}
	if !a.VerifyPassword("brandnew-1234") {
		t.Errorf("新密码应生效")
	}

	loaded, err := LoadAuth(dir)
	if err != nil {
		t.Fatalf("重新加载失败: %v", err)
	}
	if loaded.Username != "myuser" || !loaded.Initialized {
		t.Errorf("初始化结果应已落盘")
	}

	// 初始化完成后，初始密码文件必须已被删除
	if _, err := os.Stat(filepath.Join(dir, InitialPasswordFileName)); !os.IsNotExist(err) {
		t.Errorf("初始化完成后初始密码文件应已删除")
	}
}
