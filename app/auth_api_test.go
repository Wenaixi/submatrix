package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
	router := setupAuthRouter(app)

	w := postJSON(router, "/api/auth/logout", `{}`)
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
