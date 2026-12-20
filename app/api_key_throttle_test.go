package app

// APPWEB-16：api-key/Bearer 在线猜测此前零退避，管理密码下限只有 8。
// 退避复用 loginThrottle 语义，但每个中间件实例一份记录表（测试天然隔离）。

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wenaixi/submatrix/config"
	"github.com/gin-gonic/gin"
)

func TestAPIKeyGuessingIsThrottled(t *testing.T) {
	restoreGlobalConfig(t)
	config.GlobalConfig = &config.Config{APIKey: "correct-admin-key", SubscriptionKey: "sub-key"}

	app := &App{}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/api/x", app.authMiddleware(), func(c *gin.Context) { c.Status(http.StatusOK) })

	do := func(source, key string) int {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/x", nil)
		req.RemoteAddr = source
		if key != "" {
			req.Header.Set(APIAuthHeader, key)
		}
		r.ServeHTTP(w, req)
		return w.Code
	}

	const src = "198.51.100.7:1234"
	for i := 0; i < loginThrottleMaxFailures; i++ {
		if code := do(src, "wrong-key"); code != http.StatusUnauthorized {
			t.Fatalf("第 %d 次错误凭据应为 401，实际 %d", i+1, code)
		}
	}
	if code := do(src, "wrong-key"); code != http.StatusTooManyRequests {
		t.Fatalf("超过阈值必须 429，实际 %d", code)
	}
	// 冷却期内即使给出正确凭据也拒绝（与登录同语义）：否则退避形同虚设。
	if code := do(src, "correct-admin-key"); code != http.StatusTooManyRequests {
		t.Fatalf("冷却期内正确凭据也应 429，实际 %d", code)
	}

	// 没带凭据的匿名探测不计数：另一个来源连续空请求仍 401 而不是 429。
	const anon = "198.51.100.9:1234"
	for i := 0; i < loginThrottleMaxFailures+2; i++ {
		if code := do(anon, ""); code != http.StatusUnauthorized {
			t.Fatalf("匿名请求不应被退避计数，第 %d 次实际 %d", i+1, code)
		}
	}

	// 另一个来源不受牵连。
	if code := do("198.51.100.8:1234", "wrong-key"); code != http.StatusUnauthorized {
		t.Fatalf("其他来源不应被牵连，实际 %d", code)
	}
}

func TestGroupTokenGuessingIsThrottled(t *testing.T) {
	restoreGlobalConfig(t)
	config.GlobalConfig = &config.Config{APIKey: "admin-key", SubscriptionKey: "sub-secret"}

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/group/x", UnifiedAuthMiddleware(), func(c *gin.Context) { c.Status(http.StatusOK) })

	do := func(source, token string) int {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/group/x", nil)
		req.RemoteAddr = source
		if token != "" {
			req.URL.RawQuery = "token=" + token
		}
		r.ServeHTTP(w, req)
		return w.Code
	}

	const src = "203.0.113.5:99"
	for i := 0; i < loginThrottleMaxFailures; i++ {
		if code := do(src, "guess"); code != http.StatusUnauthorized {
			t.Fatalf("第 %d 次错误订阅凭据应为 401，实际 %d", i+1, code)
		}
	}
	if code := do(src, "guess"); code != http.StatusTooManyRequests {
		t.Fatalf("订阅端超过阈值必须 429，实际 %d", code)
	}
}

func TestMinPasswordLengthIs12(t *testing.T) {
	if MinPasswordLength < 12 {
		t.Fatalf("管理密码下限不得低于 12，实际 %d", MinPasswordLength)
	}
	a := &AuthConfig{Username: "u", PasswordHash: "h", SessionSecret: "s"}
	if _, err := a.WithNewCredentials("user1", "12345678901"); err == nil {
		t.Fatal("11 位密码必须被拒绝")
	}
	if _, err := a.WithNewCredentials("user1", "123456789012"); err != nil {
		t.Fatalf("12 位密码应通过: %v", err)
	}
}
