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
//
// 提速说明：限流逻辑直调 allow/fail/success，不再每条用例走 HTTP+bcrypt；
// 仅保留一条 HTTP 冒烟覆盖真实登录全链（低成本哈希夹具，生产默认 cost 不变）。

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/config"
	"github.com/gin-gonic/gin"
)

func itoa(i int) string { return strconv.Itoa(i) }

func throttleFailOnce(t *testing.T, tr *loginThrottle, src string) {
	t.Helper()
	now := time.Now()
	if !tr.allow(src, now) {
		t.Fatalf("allow(%q) 应放行", src)
	}
	if !tr.fail(src, now) {
		t.Fatalf("fail(%q) 应记录成功", src)
	}
}

// TestLoginThrottleBlocksAfterRepeatedFailures 锁定核心行为：
// 连续失败达到阈值后，即使密码正确也必须先等冷却期结束。
func TestLoginThrottleBlocksAfterRepeatedFailures(t *testing.T) {
	tr := &loginThrottle{entries: map[string]*loginThrottleEntry{}}
	const src = "10.0.0.9"
	for i := 0; i < loginThrottleMaxFailures; i++ {
		throttleFailOnce(t, tr, src)
	}
	if tr.allow(src, time.Now()) {
		t.Fatal("达到阈值后 allow 应拒绝（冷却期内不执行 bcrypt）")
	}
}

// TestLoginThrottleIsPerSource 锁定「按来源」而非全局：
// 一个来源被限流不应影响另一个来源登录。
func TestLoginThrottleIsPerSource(t *testing.T) {
	tr := &loginThrottle{entries: map[string]*loginThrottleEntry{}}
	for i := 0; i < loginThrottleMaxFailures; i++ {
		throttleFailOnce(t, tr, "10.0.0.9")
	}
	if !tr.allow("10.0.0.10", time.Now()) {
		t.Fatal("未受限来源应放行")
	}
}

// TestLoginSuccessResetsCounter 锁定成功登录清零计数：
// 输错几次后输对，不应被此前的失败拖累。
func TestLoginSuccessResetsCounter(t *testing.T) {
	tr := &loginThrottle{entries: map[string]*loginThrottleEntry{}}
	const src = "10.0.0.11"
	for i := 0; i < loginThrottleMaxFailures-1; i++ {
		throttleFailOnce(t, tr, src)
	}
	tr.success(src)
	throttleFailOnce(t, tr, src)
	tr.lock.Lock()
	st := tr.entries[src]
	tr.lock.Unlock()
	if st == nil || st.failures != 1 {
		t.Fatalf("成功后计数应清零，再失败应为 1 次，实际 %+v", st)
	}
}

// TestLoginThrottleExpires 锁定冷却期到期后自动恢复：
// 否则一次误操作会把管理员自己永久锁在门外。
func TestLoginThrottleExpires(t *testing.T) {
	tr := &loginThrottle{entries: map[string]*loginThrottleEntry{}}
	const src = "10.0.0.12"
	for i := 0; i < loginThrottleMaxFailures; i++ {
		throttleFailOnce(t, tr, src)
	}
	if tr.allow(src, time.Now()) {
		t.Fatal("冷却期内应拒绝")
	}
	tr.lock.Lock()
	if st := tr.entries[src]; st != nil {
		st.blockedUntil = time.Now().Add(-time.Second)
	}
	tr.lock.Unlock()
	if !tr.allow(src, time.Now()) {
		t.Fatal("冷却期过后应放行")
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
	tr := &loginThrottle{entries: map[string]*loginThrottleEntry{}}
	const src = "10.0.0.13"
	now := time.Now()
	for i := 0; i < loginThrottleMaxFailures; i++ {
		throttleFailOnce(t, tr, src)
	}
	tr.lock.Lock()
	for i := 0; len(tr.entries) < loginThrottleMaxEntries; i++ {
		tr.entries["fill-"+itoa(i)] = &loginThrottleEntry{failures: 1, firstFailure: now}
	}
	tr.lock.Unlock()
	// 表满：新来源 allow 必须失败关闭，且不清除原封禁。
	if tr.allow("203.0.113.200", now) {
		t.Fatal("表满时新来源应被拒绝")
	}
	tr.lock.Lock()
	st := tr.entries[src]
	blocked := st != nil && time.Now().Before(st.blockedUntil)
	tr.lock.Unlock()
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

// TestLoginHTTPFullChainSmoke 是唯一的 HTTP+bcrypt 全链冒烟：
// 错密码 401、对密码 200 且下发会话 Cookie。限流细则由直调用例覆盖。
func TestLoginHTTPFullChainSmoke(t *testing.T) {
	if bcryptCost != 12 {
		t.Fatalf("生产默认 bcrypt cost 不得改动，当前 %d", bcryptCost)
	}
	restoreGlobalConfig(t)
	config.GlobalConfig = &config.Config{}
	app, _ := middlewareTestApp(t)
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/login", app.handleLogin)
	username := app.currentAuth().Username
	post := func(body, addr string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = addr
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	if w := post(`{"username":"`+username+`","password":"wrong-password"}`, "10.0.0.20:1234"); w.Code != http.StatusUnauthorized {
		t.Fatalf("错密码应 401，实际 %d", w.Code)
	}
	w := post(`{"username":"`+username+`","password":"mid-12345678"}`, "10.0.0.20:1234")
	if w.Code != http.StatusOK {
		t.Fatalf("对密码应 200，实际 %d body=%s", w.Code, w.Body.String())
	}
	if w.Result().Header.Get("Set-Cookie") == "" {
		t.Fatal("登录成功应下发会话 Cookie")
	}
}
