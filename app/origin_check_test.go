package app

// APPWEB-6：Cookie 鉴权的状态变更请求只靠 SameSite=Lax。
// Lax 不隔离同站子域，而 JSON 绑定并不检查 Content-Type，
// 因此补一层 Origin/Referer 同源校验，并在此锁定判据。

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func originTestContext(method, host, origin, referer, xfh string) *gin.Context {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	req := httptest.NewRequest(method, "http://"+host+"/api/x", nil)
	req.Host = host
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	if referer != "" {
		req.Header.Set("Referer", referer)
	}
	if xfh != "" {
		req.Header.Set("X-Forwarded-Host", xfh)
	}
	c.Request = req
	return c
}

func TestSameOriginRequest(t *testing.T) {
	cases := []struct {
		name    string
		method  string
		host    string
		origin  string
		referer string
		xfh     string
		want    bool
	}{
		{"读请求不校验", http.MethodGet, "panel.example", "https://evil.example", "", "", true},
		{"无 Origin 无 Referer（脚本）", http.MethodPost, "panel.example", "", "", "", true},
		{"同源 POST", http.MethodPost, "panel.example", "http://panel.example", "", "", true},
		{"同源大小写不敏感", http.MethodPost, "panel.example", "http://PANEL.example", "", "", true},
		{"同源带端口", http.MethodPost, "panel.example:8199", "http://panel.example:8199", "", "", true},
		{"跨站 POST", http.MethodPost, "panel.example", "https://evil.example", "", "", false},
		{"同站子域也算跨源", http.MethodPost, "panel.example", "https://evil.panel.example", "", "", false},
		{"Origin 缺失时看 Referer", http.MethodPost, "panel.example", "", "https://evil.example/page", "", false},
		{"Referer 同源", http.MethodPost, "panel.example", "", "https://panel.example/admin", "", true},
		{"null Origin（沙箱 iframe）", http.MethodPost, "panel.example", "null", "", "", false},
		{"反代未改写 Host 时接受 XFH", http.MethodPost, "127.0.0.1:8199", "https://panel.example", "", "panel.example", true},
		{"写了 XFH 但不是该 host 仍拒绝", http.MethodPost, "127.0.0.1:8199", "https://evil.example", "", "panel.example", false},
	}
	for _, tc := range cases {
		c := originTestContext(tc.method, tc.host, tc.origin, tc.referer, tc.xfh)
		if got := sameOriginRequest(c); got != tc.want {
			t.Errorf("%s: sameOriginRequest = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// 出口级验证：requireSessionMiddleware 保护的写接口必须拒绝跨源请求，
// 同源与无 Origin（脚本）请求照常放行。
func TestSessionWriteRejectsCrossOrigin(t *testing.T) {
	a := &AuthConfig{Username: "admin", PasswordHash: "x", SessionSecret: "test-secret"}
	sess, _, err := a.IssueSession("admin")
	if err != nil {
		t.Fatal(err)
	}
	app := &App{auth: a}

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/api/auth/setup", app.requireSessionMiddleware(), func(c *gin.Context) {
		c.Status(http.StatusOK)
	})

	do := func(origin string) int {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "http://panel.example/api/auth/setup", nil)
		req.AddCookie(&http.Cookie{Name: SessionCookieName, Value: sess})
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		r.ServeHTTP(w, req)
		return w.Code
	}

	if code := do("https://evil.example"); code != http.StatusForbidden {
		t.Fatalf("跨源写请求必须 403，实际 %d", code)
	}
	if code := do("http://panel.example"); code != http.StatusOK {
		t.Fatalf("同源写请求应放行，实际 %d", code)
	}
	if code := do(""); code != http.StatusOK {
		t.Fatalf("无 Origin（脚本）应放行，实际 %d", code)
	}
}
