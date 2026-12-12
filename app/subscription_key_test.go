package app

// 本文件锁定「订阅凭据」与「管理凭据」的边界。
//
// 背景：订阅产物（mihomo.yaml 的 proxy-providers 直链）必须内嵌一个 token，
// 客户端才能拉到 all.yaml。这个 token 天然会外泄给每一个订阅使用者。
// 若它同时是 /api 的 X-API-Key，那么「拿到任意一条订阅链接 = 拿到服务器配置写权限」。
//
// 解决方式不是删除订阅 token（那会让订阅机制无法工作），而是用一个
// 独立且更低权限的 subscription-key，并保证它永不缺失：
//   - 未配置时由 App.ensureCredentials 自动生成并写回配置（不再回退 api-key）
//   - 订阅端点只认它，api-key 在订阅端被拒
//   - subscription-key 永不通过 /api 的管理中间件（这是隔离的核心）

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wenaixi/submatrix/config"
	"github.com/gin-gonic/gin"
)

// TestSubscriptionKeyDisabledFailsClosed 锁定「不回退」的核心语义：
// subscription-key 为空时订阅端点不再接受 api-key，而是失败关闭（503）。
//
// 【安全修复 2026-12-13】此前留空会退回 api-key，使订阅链接内嵌管理凭据。
// 现要求该情形必须明确拒绝，不能有任何凭据能通过。
func TestSubscriptionKeyDisabledFailsClosed(t *testing.T) {
	restoreGlobalConfig(t)
	config.GlobalConfig = &config.Config{APIKey: "admin-key"}

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(UnifiedAuthMiddleware())
	r.GET("/group/x/all.yaml", func(c *gin.Context) { c.String(http.StatusOK, "ok") })

	for _, tc := range []struct {
		name  string
		query string
		want  int
	}{
		{"未配置订阅凭据时即使带 api-key 也拒绝", "token=admin-key", http.StatusServiceUnavailable},
		{"未配置订阅凭据时无 token 同样拒绝", "", http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/group/x/all.yaml?"+tc.query, nil)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != tc.want {
				t.Fatalf("got %d, want %d", w.Code, tc.want)
			}
		})
	}
}

// TestSubscriptionKeyOverridesAPIKey 锁定职责分离：
// 一旦配置了独立的 subscription-key，订阅端点就不再接受 api-key，
// 即使 api-key 仍然有效（它只在 /api 管理端生效）。
func TestSubscriptionKeyOverridesAPIKey(t *testing.T) {
	restoreGlobalConfig(t)
	config.GlobalConfig = &config.Config{
		APIKey:          "admin-key",
		SubscriptionKey: "sub-only-key",
	}

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(UnifiedAuthMiddleware())
	r.GET("/group/x/all.yaml", func(c *gin.Context) { c.String(http.StatusOK, "ok") })

	cases := []struct {
		name  string
		query string
		want  int
	}{
		{"subscription-key 可拉订阅", "token=sub-only-key", http.StatusOK},
		{"api-key 在订阅端被拒", "token=admin-key", http.StatusUnauthorized},
		{"空 token 被拒", "", http.StatusUnauthorized},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/group/x/all.yaml?"+tc.query, nil)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != tc.want {
				t.Fatalf("got %d, want %d", w.Code, tc.want)
			}
		})
	}
}

// TestSubscriptionKeyCannotAccessAPI 是隔离的核心断言：
// 订阅凭据泄露之后，攻击者拿着它去调管理接口必须被拒。
func TestSubscriptionKeyCannotAccessAPI(t *testing.T) {
	restoreGlobalConfig(t)
	config.GlobalConfig = &config.Config{
		APIKey:          "admin-key",
		SubscriptionKey: "sub-only-key",
	}

	app, _ := middlewareTestApp(t)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(app.authMiddleware())
	r.GET("/api/x", func(c *gin.Context) { c.String(http.StatusOK, "ok") })

	cases := []struct {
		name string
		key  string
		want int
	}{
		{"api-key 可访问管理接口", "admin-key", http.StatusOK},
		{"subscription-key 被管理接口拒绝", "sub-only-key", http.StatusUnauthorized},
		{"错误 key 被拒", "wrong", http.StatusUnauthorized},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/x", nil)
			req.Header.Set(APIAuthHeader, tc.key)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != tc.want {
				t.Fatalf("got %d, want %d", w.Code, tc.want)
			}
		})
	}
}

// TestSubscriptionTokenUsedByGenerator 锁定「下发给客户端的 token」的取值：
// 配置了 subscription-key 就必须用它，否则订阅链接会带上管理员钥匙。
func TestSubscriptionTokenUsedByGenerator(t *testing.T) {
	restoreGlobalConfig(t)

	cases := []struct {
		name string
		cfg  config.Config
		want string
	}{
		{"未配置时不再回退 api-key（返回空串，由 app 层自动生成）", config.Config{APIKey: "admin-key"}, ""},
		{"配置后只下发 subscription-key", config.Config{APIKey: "admin-key", SubscriptionKey: "sub-only-key"}, "sub-only-key"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			config.GlobalConfig = &tc.cfg
			if got := config.SubscriptionToken(); got != tc.want {
				t.Fatalf("SubscriptionToken() = %q, want %q", got, tc.want)
			}
		})
	}
}
