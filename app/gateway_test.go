package app

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
	"github.com/gin-gonic/gin"
)

func TestUnifiedAuthMiddleware(t *testing.T) {
	gin.SetMode(gin.TestMode)
	expectedKey := "test-secret"

	router := gin.New()
	router.Use(UnifiedAuthMiddleware(expectedKey))
	router.GET("/protected", func(c *gin.Context) {
		c.String(http.StatusOK, "ok")
	})

	tests := []struct {
		name       string
		url        string
		headerKey  string
		headerVal  string
		wantStatus int
	}{
		{"无密钥访问被拒绝", "/protected", "", "", http.StatusUnauthorized},
		{"错误密钥访问被拒绝", "/protected?token=wrong", "", "", http.StatusUnauthorized},
		{"Query参数token正确访问成功", "/protected?token=test-secret", "", "", http.StatusOK},
		{"Query参数api_key正确访问成功", "/protected?api_key=test-secret", "", "", http.StatusOK},
		{"Header X-API-Key访问成功", "/protected", "X-API-Key", "test-secret", http.StatusOK},
		{"Header Bearer Token访问成功", "/protected", "Authorization", "Bearer test-secret", http.StatusOK},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req, _ := http.NewRequest(http.MethodGet, tt.url, nil)
			if tt.headerKey != "" {
				req.Header.Set(tt.headerKey, tt.headerVal)
			}
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)

			if w.Code != tt.wantStatus {
				t.Errorf("%s: status = %d, want %d", tt.name, w.Code, tt.wantStatus)
			}
		})
	}
}

func TestGroupRoutesDelivery(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tmpDir := t.TempDir()

	groupDir := filepath.Join(tmpDir, "groups", "free-a")
	_ = os.MkdirAll(groupDir, 0755)
	_ = os.WriteFile(filepath.Join(groupDir, "all.yaml"), []byte("proxies: []"), 0644)

	router := gin.New()
	RegisterGroupRoutes(router, tmpDir, UnifiedAuthMiddleware("secret"))

	// 正确 token 获取组订阅文件
	req, _ := http.NewRequest(http.MethodGet, "/group/free-a/all.yaml?token=secret", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d", w.Code)
	}
	if w.Body.String() != "proxies: []" {
		t.Errorf("unexpected body: %s", w.Body.String())
	}
}

// TestSubStoreProxyDisabled 未启用 Sub-Store 时必须给出明确提示，
// 而不是把请求转发到拼错的 http://127.0.0.1:（进而拨到 80 端口）。
func TestSubStoreProxyDisabled(t *testing.T) {
	gin.SetMode(gin.TestMode)

	old := config.GlobalConfig
	defer func() { config.GlobalConfig = old }()
	config.GlobalConfig = &config.Config{SubStorePort: "", APIKey: "k"}

	router := gin.New()
	_ = RegisterSubStoreProxy(router, UnifiedAuthMiddleware("k"))

	req, _ := http.NewRequest(http.MethodGet, "/sub-store/?token=k", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("未启用时应返回 503，实际 %d，body=%s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "sub-store-port") {
		t.Errorf("提示里应说明需要设置 sub-store-port，实际: %s", w.Body.String())
	}
}

// TestSubStoreProxyReadsPortAtRequestTime 反代目标必须在请求时现算，
// 这样配置热重载改端口后立刻生效，不用重启。
func TestSubStoreProxyReadsPortAtRequestTime(t *testing.T) {
	gin.SetMode(gin.TestMode)

	old := config.GlobalConfig
	defer func() { config.GlobalConfig = old }()

	// 先用一个不可达端口启动，再热切换成"未启用"，
	// 若反代读的是启动快照，第二次请求仍会尝试转发而得不到 503。
	config.GlobalConfig = &config.Config{SubStorePort: ":19999", APIKey: "k"}
	router := gin.New()
	_ = RegisterSubStoreProxy(router, UnifiedAuthMiddleware("k"))

	// 切到未启用（等价于热重载把端口清空）
	config.GlobalConfig = &config.Config{SubStorePort: "", APIKey: "k"}

	req, _ := http.NewRequest(http.MethodGet, "/sub-store/?token=k", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("热重载清空端口后应按当前配置返回 503，实际 %d", w.Code)
	}
}

// TestSubStoreAuthCookieLifecycle 覆盖面板专用鉴权：
// 无凭据 401、错误 token 401、正确 token 种 Cookie、
// 后续裸请求靠 Cookie 通过、API key 轮换后旧 Cookie 立即失效。
//
// 这里不挂真实反向代理：httptest.ResponseRecorder 没有实现 CloseNotify，
// ReverseProxy 会 panic。用轻量 handler 只验证鉴权语义，
// 反代本身由 TestStripSubStorePrefix 覆盖路径改写。
func TestSubStoreAuthCookieLifecycle(t *testing.T) {
	gin.SetMode(gin.TestMode)

	old := config.GlobalConfig
	defer func() { config.GlobalConfig = old }()
	config.GlobalConfig = &config.Config{SubStorePort: ":19999", APIKey: "k1"}

	router := gin.New()
	grp := router.Group("/sub-store")
	grp.Use(SubStoreAuthMiddleware())
	grp.Any("/*path", func(c *gin.Context) {
		c.String(http.StatusOK, "passed")
	})

	do := func(uri string, cookie *http.Cookie) *httptest.ResponseRecorder {
		req, _ := http.NewRequest(http.MethodGet, uri, nil)
		if cookie != nil {
			req.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w
	}

	// 无任何凭据：必须 401，不能把面板接口变成裸奔
	if w := do("/sub-store/api/subs", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("无凭据应为 401，实际 %d", w.Code)
	}

	// 错误 token：必须 401
	if w := do("/sub-store/api/subs?token=wrong", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("错误 token 应为 401，实际 %d", w.Code)
	}

	// 错误 Cookie：必须 401
	if w := do("/sub-store/api/subs", &http.Cookie{Name: subStoreCookieName, Value: "bogus"}); w.Code != http.StatusUnauthorized {
		t.Fatalf("伪造 Cookie 应为 401，实际 %d", w.Code)
	}

	// 正确 token：放行并种 Cookie
	w := do("/sub-store/api/subs?token=k1", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("正确 token 应放行，实际 %d", w.Code)
	}
	cookie := w.Header().Get("Set-Cookie")
	if !strings.Contains(cookie, subStoreCookieName+"=") {
		t.Fatalf("首次带 token 进入应种 Cookie，实际 Set-Cookie=%q", cookie)
	}
	if !strings.Contains(cookie, "HttpOnly") {
		t.Errorf("Cookie 必须是 HttpOnly，实际 %q", cookie)
	}
	if !strings.Contains(cookie, "Path=/sub-store") {
		t.Errorf("Cookie Path 必须限定 /sub-store，实际 %q", cookie)
	}
	if strings.Contains(cookie, "k1") {
		t.Errorf("Cookie 不能下发明文 API key，实际 %q", cookie)
	}

	// 取出 Cookie 值，模拟面板后续裸请求
	pair := strings.SplitN(strings.TrimPrefix(strings.Split(cookie, ";")[0], " "), "=", 2)
	if len(pair) != 2 {
		t.Fatalf("Cookie 格式异常: %q", cookie)
	}
	if w := do("/sub-store/api/subs", &http.Cookie{Name: pair[0], Value: pair[1]}); w.Code != http.StatusOK {
		t.Fatal("持有效 Cookie 的裸请求应放行")
	}

	// 轮换 API key：旧 Cookie 必须立刻失效（不能成为长期后门）
	config.GlobalConfig = &config.Config{SubStorePort: ":19999", APIKey: "k2"}
	if w := do("/sub-store/api/subs", &http.Cookie{Name: pair[0], Value: pair[1]}); w.Code != http.StatusUnauthorized {
		t.Fatalf("API key 轮换后旧 Cookie 应失效返回 401，实际 %d", w.Code)
	}
}

// TestStripSubStorePrefix 覆盖反代路径改写：
// 面板接口发到 /sub-store/<backendPath>/api/...，
// 转发前必须剥掉 /sub-store，否则后端会当成 SPA 路由返回 index.html。
func TestStripSubStorePrefix(t *testing.T) {
	cases := []struct{ in, want string }{
		{"/sub-store/abc/api/subs", "/abc/api/subs"},
		{"/sub-store/abc/download/sub", "/abc/download/sub"},
		{"/sub-store/", "/"},
		{"/sub-store", "/"},
		{"/abc/api/subs", "/abc/api/subs"},
	}
	for _, c := range cases {
		if got := stripSubStorePrefix(c.in); got != c.want {
			t.Errorf("stripSubStorePrefix(%q) = %q，期望 %q", c.in, got, c.want)
		}
	}
}

// TestSubStorePanelFallback 覆盖面板根路径兜底的全部分支，
// 用临时目录构造真实前端素材，不依赖本机是否装了面板。
func TestSubStorePanelFallback(t *testing.T) {
	gin.SetMode(gin.TestMode)

	old := config.GlobalConfig
	defer func() { config.GlobalConfig = old }()
	config.GlobalConfig = &config.Config{APIKey: ""}

	dir := t.TempDir()
	// 最小素材：index.html 引用 /index.js，另有静态资源与一个图片目录
	_ = os.WriteFile(filepath.Join(dir, "index.html"), []byte("<html>/index.js</html>"), 0644)
	_ = os.WriteFile(filepath.Join(dir, "index.js"), []byte("console.log(1)"), 0644)
	_ = os.WriteFile(filepath.Join(dir, "registerSW.js"), []byte("sw"), 0644)
	_ = os.WriteFile(filepath.Join(dir, "sw.js"), []byte("sw"), 0644)
	_ = os.MkdirAll(filepath.Join(dir, "images"), 0755)
	_ = os.WriteFile(filepath.Join(dir, "images", "clash.png"), []byte("png"), 0644)

	router := gin.New()
	registerPanelNoRoute(router, func() string { return dir })

	get := func(p string) *httptest.ResponseRecorder {
		req, _ := http.NewRequest(http.MethodGet, p, nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w
	}

	// 静态 JS 直出，且必须有正确的 Content-Type（否则浏览器按 text/plain 拒绝执行）
	w := get("/index.js")
	if w.Code != http.StatusOK {
		t.Errorf("/index.js 应直出 200，实际 %d", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); !strings.Contains(ct, "javascript") {
		t.Errorf("/index.js 应为 JS 类型，实际 %q", ct)
	}

	// 子目录静态资源
	if w := get("/images/clash.png"); w.Code != http.StatusOK {
		t.Errorf("/images/clash.png 应直出 200，实际 %d", w.Code)
	}

	// 前端路由（无扩展名）交 index.html
	w = get("/subs")
	if w.Code != http.StatusOK {
		t.Errorf("/subs 应返回面板 200，实际 %d", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Errorf("/subs 应返回 HTML，实际 %q", ct)
	}
	if !strings.Contains(w.Body.String(), "/index.js") {
		t.Errorf("/subs 应返回 index.html 内容，实际 %q", w.Body.String())
	}

	// service worker 必须被阻止（scope:"/" 会接管整个 origin），
	// 但要返回合法的空 JS 而不是 404——404 会让浏览器报 MIME 错误并中断脚本加载链。
	for _, p := range []string{"/sw.js", "/registerSW.js", "/workbox-abc.js"} {
		w := get(p)
		if w.Code != http.StatusOK {
			t.Errorf("%s 应返回 200 的空 JS，实际 %d", p, w.Code)
		}
		if ct := w.Header().Get("Content-Type"); !strings.Contains(ct, "javascript") {
			t.Errorf("%s 必须是 JS 类型，实际 %q", p, ct)
		}
		if strings.Contains(w.Body.String(), "serviceWorker") {
			t.Errorf("%s 不能包含真实注册逻辑，实际 %q", p, w.Body.String())
		}
	}

	// 带扩展名但不存在：404，不能回退成 index.html 掩盖错误
	if w := get("/nope.png"); w.Code != http.StatusNotFound {
		t.Errorf("缺失的图片应 404，实际 %d", w.Code)
	}

	// 路径穿越必须逃不出前端目录：指向一个前端目录里不存在的外部文件
	if w := get("/../../../../Windows/win.ini"); w.Code != http.StatusNotFound {
		if strings.Contains(w.Body.String(), "[fonts]") {
			t.Errorf("路径穿越逃出了前端目录，body=%q", w.Body.String())
		}
	}

	// 非 GET/HEAD 不允许（面板只有读取需求）
	req, _ := http.NewRequest(http.MethodPost, "/subs", nil)
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusNotFound {
		t.Errorf("POST /subs 应 404，实际 %d", w.Code)
	}

	// 面板必须下发放宽的 CSP：Vue 运行时用 new Function 编译模板，
	// 严格的 script-src 'self' 会让 #app 静默空白（实测 EvalError）。
	w = get("/subs")
	if csp := w.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "unsafe-eval") {
		t.Errorf("面板页面 CSP 必须放行 unsafe-eval，实际 %q", csp)
	}
	w = get("/index.js")
	if csp := w.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "unsafe-eval") {
		t.Errorf("面板静态资源 CSP 必须放行 unsafe-eval，实际 %q", csp)
	}

	// 目录为空（面板未就绪）时全部 404，不能穿帮
	emptyRouter := gin.New()
	registerPanelNoRoute(emptyRouter, func() string { return "" })
	req, _ = http.NewRequest(http.MethodGet, "/subs", nil)
	w = httptest.NewRecorder()
	emptyRouter.ServeHTTP(w, req)
	if w.Code != http.StatusNotFound {
		t.Errorf("面板未就绪时应 404，实际 %d", w.Code)
	}
}
