package app

// 本文件锁定登录失败的退避策略。
//
// 背景：bcrypt cost 12 单次校验约 200-400ms，这是刻意的（防离线爆破）。
// 但它同时让登录接口成为廉价 DoS 开关：攻击者并发打几千次错误密码，
// CPU 会被 bcrypt 吃满，正常管理操作随之卡死。
//
// 策略：同一来源在窗口期内失败达到阈值后，在冷却期内直接返回 429，
// 不再执行 bcrypt。成功登录清零。这是「失败关闭」而非「全局计数器」——
// 单管理员模型下，按来源限流即可，不需要引入额外的持久化状态。

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/config"
	"github.com/gin-gonic/gin"
)

// TestLoginThrottleBlocksAfterRepeatedFailures 锁定核心行为：
// 连续失败达到阈值后，即使密码正确也必须先等冷却期结束。
func TestLoginThrottleBlocksAfterRepeatedFailures(t *testing.T) {
	restoreGlobalConfig(t)
	config.GlobalConfig = &config.Config{}
	app, _ := middlewareTestApp(t)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/login", app.handleLogin)

	username := app.currentAuth().Username
	goodBody := `{"username":"` + username + `","password":"mid-12345678"}`
	badBody := `{"username":"` + username + `","password":"wrong-password"}`

	// 前 loginThrottleMaxFailures 次失败应是 401（正常校验）
	for i := 0; i < loginThrottleMaxFailures; i++ {
		req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(badBody))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = "10.0.0.9:1234"
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("第 %d 次失败应为 401，实际 %d", i+1, w.Code)
		}
	}

	// 达到阈值后，正确密码也应被 429 拦住（退避期内不执行 bcrypt）
	req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(goodBody))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "10.0.0.9:1234"
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("达到阈值后应 429，实际 %d", w.Code)
	}
}

// TestLoginThrottleIsPerSource 锁定「按来源」而非全局：
// 一个来源被限流不应影响另一个来源登录。
func TestLoginThrottleIsPerSource(t *testing.T) {
	restoreGlobalConfig(t)
	config.GlobalConfig = &config.Config{}
	app, _ := middlewareTestApp(t)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/login", app.handleLogin)

	username := app.currentAuth().Username
	badBody := `{"username":"` + username + `","password":"wrong-password"}`
	goodBody := `{"username":"` + username + `","password":"mid-12345678"}`

	// 把 10.0.0.9 打到限流
	for i := 0; i < loginThrottleMaxFailures; i++ {
		req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(badBody))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = "10.0.0.9:1234"
		r.ServeHTTP(httptest.NewRecorder(), req)
	}

	// 另一个来源仍应能正常登录
	req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(goodBody))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "10.0.0.10:1234"
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("未受限的来源应能登录，实际 %d", w.Code)
	}
}

// TestLoginSuccessResetsCounter 锁定成功登录清零计数：
// 输错几次后输对，不应被此前的失败拖累。
func TestLoginSuccessResetsCounter(t *testing.T) {
	restoreGlobalConfig(t)
	config.GlobalConfig = &config.Config{}
	app, _ := middlewareTestApp(t)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/login", app.handleLogin)

	username := app.currentAuth().Username
	goodBody := `{"username":"` + username + `","password":"mid-12345678"}`
	badBody := `{"username":"` + username + `","password":"wrong-password"}`

	// 失败阈值减一次，还不到限流
	for i := 0; i < loginThrottleMaxFailures-1; i++ {
		req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(badBody))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = "10.0.0.11:1234"
		r.ServeHTTP(httptest.NewRecorder(), req)
	}

	// 成功一次
	req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(goodBody))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "10.0.0.11:1234"
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("未达阈值时正确密码应能登录，实际 %d", w.Code)
	}

	// 计数已清零，再失败一次仍应是 401 而非 429
	req = httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(badBody))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "10.0.0.11:1234"
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("成功后计数应清零，再失败应为 401，实际 %d", w.Code)
	}
}

// TestLoginThrottleExpires 锁定冷却期到期后自动恢复：
// 否则一次误操作会把管理员自己永久锁在门外。
func TestLoginThrottleExpires(t *testing.T) {
	restoreGlobalConfig(t)
	config.GlobalConfig = &config.Config{}
	app, _ := middlewareTestApp(t)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/login", app.handleLogin)

	username := app.currentAuth().Username
	badBody := `{"username":"` + username + `","password":"wrong-password"}`
	goodBody := `{"username":"` + username + `","password":"mid-12345678"}`

	for i := 0; i < loginThrottleMaxFailures; i++ {
		req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(badBody))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = "10.0.0.12:1234"
		r.ServeHTTP(httptest.NewRecorder(), req)
	}

	// 把时间推过冷却窗口，直接操作内部状态，不真的 sleep
	app.loginThrottle.lock.Lock()
	if st := app.loginThrottle.entries["10.0.0.12"]; st != nil {
		st.blockedUntil = time.Now().Add(-time.Second)
	}
	app.loginThrottle.lock.Unlock()

	req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(goodBody))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "10.0.0.12:1234"
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("冷却期过后应能登录，实际 %d", w.Code)
	}
}

// TestLoginThrottleNoResetBypass 锁定「灌表不能解除封禁」。
//
// 原实现的 gcLocked 在清理过期条目后仍超限时会把整张表重置。
// 这给了攻击者一条解封路径：用 4096 个不同来源各失败一次把表灌满，
// 触发重置，自己原本的封禁记录一并消失，于是可以继续爆破。
//
// 正确行为：表满且清理不出空间时，拒绝为新来源记录（失败关闭），
// 已封禁的来源保持封禁。
func TestLoginThrottleNoResetBypass(t *testing.T) {
	restoreGlobalConfig(t)
	config.GlobalConfig = &config.Config{}
	app, _ := middlewareTestApp(t)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/login", app.handleLogin)

	username := app.currentAuth().Username
	badBody := `{"username":"` + username + `","password":"wrong-password"}`

	// 先让 10.0.0.13 被打到封禁
	for i := 0; i < loginThrottleMaxFailures; i++ {
		req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(badBody))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = "10.0.0.13:1234"
		r.ServeHTTP(httptest.NewRecorder(), req)
	}

	// 灌表：用大量不同来源各失败一次
	throttle := app.loginThrottleState()
	throttle.lock.Lock()
	now := time.Now()
	// 直接向内部表填充到上限（模拟大量活跃攻击源）
	for i := 0; i < loginThrottleMaxEntries-2; i++ {
		k := "203.0.113." + string(rune('a'+i%26)) + "-" + string(rune('a'+i/26))
		throttle.entries[k] = &loginThrottleEntry{failures: 1, firstFailure: now}
	}
	throttle.lock.Unlock()

	// 灌满后仍再失败一次，触发 fail 里的满表分支
	req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(badBody))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "203.0.113.200:1234"
	r.ServeHTTP(httptest.NewRecorder(), req)

	// 关键断言：原本被封禁的 10.0.0.13 必须仍然被封禁
	throttle.lock.Lock()
	st := throttle.entries["10.0.0.13"]
	blocked := st != nil && time.Now().Before(st.blockedUntil)
	throttle.lock.Unlock()

	if !blocked {
		t.Fatal("灌表后原封禁记录不应被清除（整体重置即解封绕过）")
	}
}

// TestLoginThrottleFullTableRejectsNewSourceWithoutBcrypt 锁定表满新来源拒绝（W-05）：
// 表已满且清不出过期条目时，allow 必须对新来源返回 false（429、不跑 bcrypt）。
// 此前 allow 对新来源无条件放行，fail 又记不下新来源，限流在最常见的攻击形态下失效。
func TestLoginThrottleFullTableRejectsNewSourceWithoutBcrypt(t *testing.T) {
	tr := &loginThrottle{entries: make(map[string]*loginThrottleEntry)}
	now := time.Now()
	for i := 0; i < loginThrottleMaxEntries; i++ {
		k := "192.0.2." + string(rune('a'+i%26)) + "-" + string(rune('a'+i/26))
		tr.entries[k] = &loginThrottleEntry{failures: 1, firstFailure: now}
	}
	if tr.allow("198.51.100.9", now) {
		t.Fatal("表满且无过期条目时，新来源必须被拒绝（失败关闭）")
	}
	// 表内已知来源走原有窗口/封禁路径，不受表满影响。
	known := ""
	for k := range tr.entries {
		known = k
		break
	}
	if !tr.allow(known, now) {
		t.Fatal("表内来源在未封禁时应放行")
	}
}
