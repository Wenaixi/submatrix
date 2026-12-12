package app

// 本文件锁定剩余的三项加固（2026-11-27 第二轮）：
//   M-4  保存组配置时校验 URL scheme，配置层就给出即时反馈
//   P1-15 /api 与 /group 统一接受 Bearer，避免脚本使用者困惑
//   P1-19 热重载补 ensureAPIKey，让热重载与启动路径口径一致

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
	"github.com/gin-gonic/gin"
)

// TestValidateGroupURLScheme 锁定向 M-4：配置层拒绝非 http/https 的订阅源。
//
// 执行层（expandGroupRelativeURL）已经拦得住，但用户写完 file:// 后
// 要到检测时才看到一条间接错误。在保存时立刻拒绝，反馈更直接，
// 也避免将来某个新调用点绕过执行层时直接变成本地文件读取。
func TestValidateGroupURLScheme(t *testing.T) {
	cases := []struct {
		url  string
		want bool // true = 合法
	}{
		{"https://example.com/sub.yaml", true},
		{"http://example.com/sub.yaml", true},
		// 相对路径是系统内引用（/group/x/all.yaml），必须放行
		{"/group/free-a/all.yaml", true},
		{"file:///etc/passwd", false},
		{"ftp://example.com/x", false},
		{"gopher://example.com/x", false},
		{"data:text/plain,hello", false},
		{"", false},
		{"   ", false},
		{"javascript:alert(1)", false},
	}
	for _, c := range cases {
		if got := isValidSubURL(c.url); got != c.want {
			t.Errorf("isValidSubURL(%q) = %v, want %v", c.url, got, c.want)
		}
	}
}

// TestGroupURLSchemeRejectedOnSave 锁定保存入口真的会拒绝：
// 上面的纯函数测试只证明判定正确，这里证明写入路径接上了。
func TestGroupURLSchemeRejectedOnSave(t *testing.T) {
	restoreGlobalConfig(t)
	app, dir := middlewareTestApp(t)
	_ = dir
	config.GlobalConfig = &config.Config{APIKey: "the-api-key"}

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(app.authMiddleware())
	r.POST("/api/groups", app.saveGroupsHandler)

	// 组名合法、但 URL 是 file://
	body := `{"groups":[{"name":"evil","urls":["file:///etc/passwd"],"enabled":true}]}`
	req := httptest.NewRequest(http.MethodPost, "/api/groups", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(APIAuthHeader, "the-api-key")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("file:// 订阅源应 400，实际 %d body=%s", w.Code, w.Body.String())
	}
}

// TestAPIAcceptsBearerToken 锁定 P1-15：/api 与 /group 统一接受 Bearer。
//
// 改造前：/api 只认 X-API-Key，/group 认 Bearer，同一把凭据在两种入口
// 表现不一致，脚本作者反复踩坑。
func TestAPIAcceptsBearerToken(t *testing.T) {
	restoreGlobalConfig(t)
	app, _ := middlewareTestApp(t)
	config.GlobalConfig = &config.Config{APIKey: "the-api-key"}

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(app.authMiddleware())
	r.GET("/api/x", func(c *gin.Context) { c.String(http.StatusOK, "ok") })

	cases := []struct {
		name   string
		header string
		value  string
		want   int
	}{
		{"X-API-Key 仍可用", APIAuthHeader, "the-api-key", http.StatusOK},
		{"Bearer 现在可用", "Authorization", "Bearer the-api-key", http.StatusOK},
		{"Bearer 小写前缀也认", "Authorization", "bearer the-api-key", http.StatusOK},
		{"错误 Bearer 被拒", "Authorization", "Bearer wrong", http.StatusUnauthorized},
		{"空 Bearer 被拒", "Authorization", "Bearer ", http.StatusUnauthorized},
		{"无任何凭据被拒", "", "", http.StatusUnauthorized},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/x", nil)
			if tc.header != "" {
				req.Header.Set(tc.header, tc.value)
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != tc.want {
				t.Fatalf("got %d, want %d", w.Code, tc.want)
			}
		})
	}
}

// TestSubscriptionKeyCannotAccessAPIViaBearer 是隔离的补充断言：
// 开了 Bearer 之后，订阅凭据同样不能借 Bearer 溜进管理接口。
func TestSubscriptionKeyCannotAccessAPIViaBearer(t *testing.T) {
	restoreGlobalConfig(t)
	app, _ := middlewareTestApp(t)
	config.GlobalConfig = &config.Config{
		APIKey:          "admin-key",
		SubscriptionKey: "sub-only-key",
	}

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(app.authMiddleware())
	r.GET("/api/x", func(c *gin.Context) { c.String(http.StatusOK, "ok") })

	req := httptest.NewRequest(http.MethodGet, "/api/x", nil)
	req.Header.Set("Authorization", "Bearer sub-only-key")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("订阅凭据不应通过 Bearer 进管理接口，实际 %d", w.Code)
	}
}

// 凭据在热重载后仍非空。
//
// 改造前：配置里 api-key 被清空后，启动路径会重新生成，
// 但热重载路径不会，于是 /api 全 401 而 /group 继续用启动快照的旧 key，
// 两套口径分裂成「不同密钥值」。
func TestEnsureAPIKeyOnReload(t *testing.T) {
	restoreGlobalConfig(t)
	config.GlobalConfig = &config.Config{SubscriptionKey: "sub-key"}

	app := &App{}
	app.ensureCredentials()
	first := config.GlobalConfig.APIKey
	if first == "" {
		t.Fatal("ensureCredentials 应生成非空 api-key")
	}

	// 模拟热重载把 api-key 清空
	config.GlobalConfig.APIKey = ""
	app.ensureCredentials()
	second := config.GlobalConfig.APIKey
	if second == "" {
		t.Fatal("热重载后 api-key 被清空时应重新生成，否则 /api 会全部 401")
	}
	if second == first {
		t.Log("重新生成的 key 与首次相同（环境变量兜底），属允许情形")
	}
}

// TestDualCredentialHeadersNoBypass 锁定「同时发两种头」不能互相顶替。
//
// 凭据解析是 X-API-Key 优先、空才看 Bearer。这个顺序必须固定：
// 若改成「任一命中即放行」，攻击者只要在 X-API-Key 里塞一个无效值、
// 在 Bearer 里塞订阅凭据，就可能触发某个分支的错误放行。
func TestDualCredentialHeadersNoBypass(t *testing.T) {
	restoreGlobalConfig(t)
	app, _ := middlewareTestApp(t)
	config.GlobalConfig = &config.Config{
		APIKey:          "admin-key",
		SubscriptionKey: "sub-only-key",
	}

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(app.authMiddleware())
	r.GET("/api/x", func(c *gin.Context) { c.String(http.StatusOK, "ok") })

	cases := []struct {
		name  string
		xkey  string
		bear  string
		want  int
	}{
		{"订阅钥在 X-API-Key、管理钥在 Bearer：X-API-Key 优先故拒",
			"sub-only-key", "Bearer admin-key", http.StatusUnauthorized},
		{"管理钥在 X-API-Key、订阅钥在 Bearer：X-API-Key 优先故放行",
			"admin-key", "Bearer sub-only-key", http.StatusOK},
		{"两个都是订阅钥：拒", "sub-only-key", "Bearer sub-only-key", http.StatusUnauthorized},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/x", nil)
			req.Header.Set(APIAuthHeader, tc.xkey)
			req.Header.Set("Authorization", tc.bear)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != tc.want {
				t.Fatalf("got %d, want %d", w.Code, tc.want)
			}
		})
	}
}

// TestExtractBearerEdge 锁定 Bearer 解析的边界行为。
//
// 重点是 "bearerx"（无空格分隔）必须返回空串 —— 若实现写成
// strings.TrimPrefix(strings.ToLower(h), "bearer")，它会把 "bearerx" 解析成 "x"，
// 于是任何以 bearer 开头的垃圾串都能被当作凭据参与比对。
func TestExtractBearerEdge(t *testing.T) {
	cases := []struct{ in, want string }{
		{"Bearer abc", "abc"},
		{"bearer abc", "abc"},
		{"BEARER abc", "abc"},
		{"Bearer  abc", "abc"},
		{"bearerx", ""},
		{"bearer ", ""},
		{"bearer", ""},
		{"", ""},
		{"Basic abc", ""},
	}
	for _, c := range cases {
		if got := extractBearerToken(c.in); got != c.want {
			t.Errorf("extractBearerToken(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
