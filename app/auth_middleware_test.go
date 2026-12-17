package app

import (
	"crypto/rand"
	"encoding/hex"
	"html/template"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/config"
	"github.com/Wenaixi/submatrix/webui"
	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
)

// middlewareTestApp 构造一个凭据可用的 App，并把密码设成可控值。
// 密码本身不影响中间件测试，但走一遍 SetPassword 能保证会话密钥是真实生效的。
func middlewareTestApp(t *testing.T) (*App, string) {
	t.Helper()
	dir := t.TempDir()
	app := &App{configPath: filepath.Join(dir, "config.yaml")}
	if err := app.ensureAuth(); err != nil {
		t.Fatalf("ensureAuth 失败: %v", err)
	}
	if err := setTestPasswordLowCost(app.currentAuth(), "mid-12345678"); err != nil {
		t.Fatalf("设低成本密码失败: %v", err)
	}
	return app, dir
}

func setTestPasswordLowCost(a *AuthConfig, plain string) error {
	hash, err := bcrypt.GenerateFromPassword([]byte(plain), bcrypt.MinCost)
	if err != nil {
		return err
	}
	sec := make([]byte, 32)
	if _, err := rand.Read(sec); err != nil {
		return err
	}
	a.PasswordHash = string(hash)
	a.SessionSecret = hex.EncodeToString(sec)
	a.UpdatedAt = time.Now().UTC()
	return nil
}

// TestSessGroupBodyLimit 锁定会话组请求体上限（W-07，真路由）：
// 直调 registerAuthRoutes 建真路由（不是测试自建组），再带有效会话发
// 超限 body 到 /api/auth/setup，断言被拒。setup 在超限时会解析失败
// 回 400「请求格式错误」——这正是 MaxBytesReader 在 ShouldBindJSON
// 阶段报错的真实形态。删掉 server.go 里 sess 组的
// bodyLimitMiddleware(1<<10) 一行，本条应变红：真 handler 会把超限
// username 读完整、走到用户名校验回「用户名只能包含...」400 文案，
// 或在密码校验处回不同文案——只要断言钉的是「请求格式错误」这个
// 超限独有信号，删限额行必红。
func TestSessGroupBodyLimit(t *testing.T) {
	restoreGlobalConfig(t)
	app, dir := middlewareTestApp(t)
	config.GlobalConfig = &config.Config{APIKey: "k"}

	gin.SetMode(gin.TestMode)
	r := gin.New()
	app.registerAuthRoutes(r, dir)

	auth := app.currentAuth()
	token, _, err := auth.IssueSession(auth.Username)
	if err != nil {
		t.Fatalf("签发会话失败: %v", err)
	}
	big := `{"username":"` + strings.Repeat("a", 3000) + `","password":"x"}`
	req := httptest.NewRequest(http.MethodPost, "/api/auth/setup", strings.NewReader(big))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(&http.Cookie{Name: SessionCookieName, Value: token})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "请求格式错误") {
		t.Fatalf("超限 body 应在解析阶段被拒（400 请求格式错误），实际 code=%d body=%s", w.Code, w.Body.String())
	}
}

// TestPageAuthRejectsAPIKey 锁定核心安全语义：
// api-key 会明文写进订阅产物，拿到订阅的人就持有它，
// 因此它绝不能成为网页登录凭据。
func TestPageAuthRejectsAPIKey(t *testing.T) {
	restoreGlobalConfig(t)
	app, _ := middlewareTestApp(t)
	config.GlobalConfig = &config.Config{APIKey: "the-api-key"}

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(app.pageAuthMiddleware())
	r.GET("/admin", func(c *gin.Context) { c.String(http.StatusOK, "ok") })

	cases := []struct {
		name  string
		visit func(*http.Request)
	}{
		{"api-key 作为 Cookie", func(r *http.Request) {
			r.AddCookie(&http.Cookie{Name: "scp_api_key", Value: "the-api-key"})
		}},
		{"api-key 作为查询参数 api_key", func(r *http.Request) {
			r.URL.RawQuery = "api_key=the-api-key"
		}},
		{"api-key 作为查询参数 token", func(r *http.Request) {
			r.URL.RawQuery = "token=the-api-key"
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/admin", nil)
			tc.visit(req)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code == http.StatusOK {
				t.Errorf("api-key 不应能登录网页，实际返回 200")
			}
			if w.Code != http.StatusFound {
				t.Errorf("未登录访问页面应 302 到登录页，实际 %d", w.Code)
			}
		})
	}
}

// TestPageAuthAcceptsSession 验证有效会话仍能正常打开页面。
func TestPageAuthAcceptsSession(t *testing.T) {
	restoreGlobalConfig(t)
	app, _ := middlewareTestApp(t)
	config.GlobalConfig = &config.Config{APIKey: "the-api-key"}
	a := app.currentAuth()
	session, _, err := a.IssueSession(a.Username)
	if err != nil {
		t.Fatalf("IssueSession 失败: %v", err)
	}

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(app.pageAuthMiddleware())
	r.GET("/admin", func(c *gin.Context) { c.String(http.StatusOK, "ok") })

	req := httptest.NewRequest(http.MethodGet, "/admin", nil)
	req.AddCookie(&http.Cookie{Name: SessionCookieName, Value: session})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("有效会话应通过，实际 %d", w.Code)
	}
}

// TestAPIMiddlewareAcceptsSessionAndAPIKey 锁定 /api 的双凭据模型：
// 网页 Ajax 用会话，脚本与外部工具用 X-API-Key，其余一律拒绝。
func TestAPIMiddlewareAcceptsSessionAndAPIKey(t *testing.T) {
	restoreGlobalConfig(t)
	app, _ := middlewareTestApp(t)
	config.GlobalConfig = &config.Config{APIKey: "the-api-key"}
	a := app.currentAuth()
	session, _, err := a.IssueSession(a.Username)
	if err != nil {
		t.Fatalf("IssueSession 失败: %v", err)
	}

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(app.authMiddleware())
	r.GET("/api/x", func(c *gin.Context) { c.String(http.StatusOK, "ok") })

	cases := []struct {
		name  string
		visit func(*http.Request)
		want  int
	}{
		{"会话 Cookie", func(r *http.Request) {
			r.AddCookie(&http.Cookie{Name: SessionCookieName, Value: session})
		}, http.StatusOK},
		{"X-API-Key 请求头", func(r *http.Request) {
			r.Header.Set(APIAuthHeader, "the-api-key")
		}, http.StatusOK},
		{"旧 scp_api_key Cookie 不再被接受", func(r *http.Request) {
			r.AddCookie(&http.Cookie{Name: "scp_api_key", Value: "the-api-key"})
		}, http.StatusUnauthorized},
		{"api-key 走查询参数不再被接受", func(r *http.Request) {
			r.URL.RawQuery = "token=the-api-key"
		}, http.StatusUnauthorized},
		{"错误的 X-API-Key", func(r *http.Request) {
			r.Header.Set(APIAuthHeader, "wrong-key")
		}, http.StatusUnauthorized},
		{"什么都没有", func(r *http.Request) {}, http.StatusUnauthorized},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/x", nil)
			tc.visit(req)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != tc.want {
				t.Errorf("期望 %d，实际 %d", tc.want, w.Code)
			}
		})
	}
}

// TestAPIMiddlewareSurvivesNilGlobalConfig 覆盖配置尚未加载的场景：
// 测试环境常不设 GlobalConfig，中间件不得因此 panic。
func TestAPIMiddlewareSurvivesNilGlobalConfig(t *testing.T) {
	restoreGlobalConfig(t)
	app, _ := middlewareTestApp(t)
	config.GlobalConfig = nil

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(app.authMiddleware())
	r.GET("/api/x", func(c *gin.Context) { c.String(http.StatusOK, "ok") })

	req := httptest.NewRequest(http.MethodGet, "/api/x", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusUnauthorized {
		t.Errorf("无凭据且全局配置为 nil 时应 401，实际 %d", w.Code)
	}
}

// TestUnifiedAuthStillRejectsSession 是反向守护：
// 订阅端点只认 token，网页会话是浏览器凭据，不该能拉订阅。
// 该中间件本任务不改，此测试只验证它没有被顺手改坏。
func TestUnifiedAuthStillRejectsSession(t *testing.T) {
	restoreGlobalConfig(t)
	app, _ := middlewareTestApp(t)
	// 显式给订阅凭据：否则中间件在「凭据未配置」时返回 503，
	// 本用例会因为不是 200 而假通过，实际却没验证到「会话被拒」。
	config.GlobalConfig = &config.Config{APIKey: "the-api-key", SubscriptionKey: "the-sub-token"}
	a := app.currentAuth()
	session, _, err := a.IssueSession(a.Username)
	if err != nil {
		t.Fatalf("IssueSession 失败: %v", err)
	}

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(UnifiedAuthMiddleware())
	r.GET("/group/x", func(c *gin.Context) { c.String(http.StatusOK, "ok") })

	req := httptest.NewRequest(http.MethodGet, "/group/x", nil)
	req.AddCookie(&http.Cookie{Name: SessionCookieName, Value: session})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code == http.StatusOK {
		t.Errorf("订阅端点不应接受网页会话")
	}
}

// TestSetupPageRequiresSession 验证初始化页的会话守卫。
//
// 加载真实模板而不是绕开渲染：这样「有会话 → 200」同时验证了
// setup.html 本身可被解析与渲染，模板损坏会在这里暴露。
func TestSetupPageRequiresSession(t *testing.T) {
	restoreGlobalConfig(t)
	app, _ := middlewareTestApp(t)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.SetHTMLTemplate(template.Must(template.New("").ParseFS(webui.TemplatesFS, TemplatePattern)))
	r.GET("/setup", app.setupPageHandler())

	// 无会话 → 重定向到 /login
	req := httptest.NewRequest(http.MethodGet, "/setup", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusFound {
		t.Errorf("未登录访问 /setup 应 302，实际 %d", w.Code)
	}
	if loc := w.Header().Get("Location"); loc != "/login" {
		t.Errorf("应重定向到 /login，实际 %q", loc)
	}

	// 无效会话 → 同样重定向
	reqBad := httptest.NewRequest(http.MethodGet, "/setup", nil)
	reqBad.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "forged.session"})
	wBad := httptest.NewRecorder()
	r.ServeHTTP(wBad, reqBad)
	if wBad.Code != http.StatusFound {
		t.Errorf("伪造会话访问 /setup 应 302，实际 %d", wBad.Code)
	}

	// 有效会话 → 200，且真实模板渲染成功
	a := app.currentAuth()
	session, _, err := a.IssueSession(a.Username)
	if err != nil {
		t.Fatalf("IssueSession 失败: %v", err)
	}
	reqOK := httptest.NewRequest(http.MethodGet, "/setup", nil)
	reqOK.AddCookie(&http.Cookie{Name: SessionCookieName, Value: session})
	wOK := httptest.NewRecorder()
	r.ServeHTTP(wOK, reqOK)
	if wOK.Code != http.StatusOK {
		t.Errorf("有效会话访问 /setup 应 200，实际 %d: %s", wOK.Code, wOK.Body.String())
	}
	if body := wOK.Body.String(); body == "" {
		t.Errorf("setup.html 渲染为空，模板可能损坏")
	}

	// 凭据未加载 → 503，给出可操作提示
	empty := &App{configPath: app.configPath}
	gin.SetMode(gin.TestMode)
	rNoAuth := gin.New()
	rNoAuth.GET("/setup", empty.setupPageHandler())
	req503 := httptest.NewRequest(http.MethodGet, "/setup", nil)
	w503 := httptest.NewRecorder()
	rNoAuth.ServeHTTP(w503, req503)
	if w503.Code != http.StatusServiceUnavailable {
		t.Errorf("凭据未加载时 /setup 应 503，实际 %d", w503.Code)
	}
}
