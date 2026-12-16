package app

// 本文件是 appweb 批次（登录限流预占、登出失败不 ok、改密并发、分享落盘、
// 文件权限）的回归测试。每条都先构造能失败的输入，而不是只跑一遍正常路径。

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/config"
	"github.com/gin-gonic/gin"
)

// TestLoginThrottleConcurrentReserve 锁定「allow 原子预占」：
// 一批并发请求同时通过 allow 时，只有前 maxFailures 次能拿到名额，
// 其余必须被拒；若 allow 只看已落账的 failures，并发请求会全部穿过、
// 全部跑满 bcrypt（先能红）。
func TestLoginThrottleConcurrentReserve(t *testing.T) {
	tr := &loginThrottle{entries: make(map[string]*loginThrottleEntry)}
	now := time.Now()
	const attempts = loginThrottleMaxFailures + 5
	var wg sync.WaitGroup
	var mu sync.Mutex
	allowed := 0
	for i := 0; i < attempts; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if tr.allow("10.9.9.9", now) {
				mu.Lock()
				allowed++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if allowed != loginThrottleMaxFailures {
		t.Fatalf("并发预占应只放行 %d 次，实际放行 %d 次（预占缺失即并发绕限流）", loginThrottleMaxFailures, allowed)
	}
	// 预占结算：失败转正式计数后仍应保持封禁语义，在途计数归零。
	for i := 0; i < loginThrottleMaxFailures; i++ {
		if !tr.fail("10.9.9.9", now) {
			t.Fatalf("第 %d 次 fail 应成功", i+1)
		}
	}
	tr.lock.Lock()
	st := tr.entries["10.9.9.9"]
	tr.lock.Unlock()
	if st == nil || st.pending != 0 || st.failures != loginThrottleMaxFailures {
		t.Fatalf("结算后应为 pending=0 failures=%d，实际 %+v", loginThrottleMaxFailures, st)
	}
	if tr.allow("10.9.9.9", now) {
		t.Fatal("达到阈值结算后应被封禁，allow 仍放行")
	}
	// success 仍清零（在途预占一并清掉)。
	tr.success("10.9.9.9")
	tr.lock.Lock()
	_, exists := tr.entries["10.9.9.9"]
	tr.lock.Unlock()
	if exists {
		t.Fatal("success 后条目应被清除")
	}
	// release 撤销未结算预占：从未失败过的来源撤销后不应占名额表。
	if !tr.allow("10.9.9.10", now) {
		t.Fatal("新来源应放行")
	}
	tr.release("10.9.9.10")
	tr.lock.Lock()
	_, exists = tr.entries["10.9.9.10"]
	tr.lock.Unlock()
	if exists {
		t.Fatal("release 撤销孤预占后不应留条目")
	}
}

// TestLogoutSaveFailureReturns500NotOK 锁定登出落盘失败的语义：
// 回 500、不报 ok、不替换内存凭据、不清 Cookie（浏览器仍持旧会话，
// 与「未轮换」事实一致）。修复前失败仍回 200 {"ok":true} 并清 Cookie
// （先能红）。
func TestLogoutSaveFailureReturns500NotOK(t *testing.T) {
	app, dir := newAuthTestApp(t)
	if err := app.currentAuth().SetPassword("logout-123456"); err != nil {
		t.Fatalf("SetPassword 失败: %v", err)
	}
	router := setupAuthRouter(app)
	session := loginAndGetCookie(t, app, router, "logout-123456")
	before := app.currentAuth().SessionSecret

	// 制造落盘失败：把 auth.json 变成目录后 Rotate 的 Save 必失败。
	authPath := filepath.Join(dir, AuthFileName)
	if err := os.Remove(authPath); err != nil {
		t.Fatalf("移除 auth.json 失败: %v", err)
	}
	if err := os.Mkdir(authPath, 0o755); err != nil {
		t.Fatalf("建目录冒充 auth.json 失败: %v", err)
	}

	w := postJSONWithCookie(router, "/api/auth/logout", `{}`, session)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("登出落盘失败应回 500，实际 %d: %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), `"ok":true`) {
		t.Fatalf("落盘失败不得报 ok，实际 %s", w.Body.String())
	}
	if app.currentAuth().SessionSecret != before {
		t.Fatal("落盘失败不得替换内存凭据")
	}
	for _, c := range w.Result().Cookies() {
		if c.Name == SessionCookieName && c.MaxAge < 0 {
			t.Fatal("落盘失败不得清 Cookie（浏览器应仍持旧会话）")
		}
	}
	// 旧会话在内存凭据未轮换时仍有效（与「未轮换」一致）。
	if _, ok := app.currentAuth().VerifySession(session); !ok {
		t.Fatal("未轮换时旧会话应仍有效")
	}
}

// TestChangePasswordConcurrentNoLostUpdate 锁定并发改密不丢更新：
// 持 authMu 跨「快照校验+构造+Save+替换」后，两个并发改密只能串行生效，
// 且旧密码校验在锁内对当前凭据做——第二个改密的旧密码必须仍是先改后的
// 当前密码才通过，否则 401。修复前各持旧快照落盘会互相覆盖（先能红）。
func TestChangePasswordConcurrentNoLostUpdate(t *testing.T) {
	restoreGlobalConfig(t)
	config.GlobalConfig = &config.Config{APIKey: "k"}
	app, _ := newAuthTestApp(t)
	if err := app.currentAuth().SetPassword("start-123456"); err != nil {
		t.Fatalf("SetPassword 失败: %v", err)
	}
	if err := app.currentAuth().Save(filepath.Dir(app.configPath)); err != nil {
		t.Fatalf("Save 失败: %v", err)
	}
	// 让凭据处于 initialized=true 的正常态（改密路径要求先有会话）。
	app.authMu.Lock()
	a := *app.auth
	a.Initialized = true
	app.auth = &a
	app.authMu.Unlock()
	if err := app.currentAuth().Save(filepath.Dir(app.configPath)); err != nil {
		t.Fatalf("Save 失败: %v", err)
	}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/api/auth/login", app.handleLogin)
	r.POST("/api/auth/change-password", app.handleChangePassword)
	session := loginAndGetCookie(t, app, r, "start-123456")

	// 两路并发改密：第一路把密码改成 alpha-123456，第二路必须以 alpha 为旧密码。
	// 无锁时第二路可能基于旧快照（旧密码 start-123456）落盘覆盖第一路。
	var wg sync.WaitGroup
	codes := make([]int, 2)
	bodies := []string{
		`{"oldPassword":"start-123456","newPassword":"alpha-123456"}`,
		`{"oldPassword":"alpha-123456","newPassword":"bravo-123456"}`,
	}
	// 第一路先发，第二路延迟极短跟进，最大化无锁交错窗口。
	wg.Add(1)
	go func() {
		defer wg.Done()
		codes[0] = postJSONWithCookie(r, "/api/auth/change-password", bodies[0], session).Code
	}()
	time.Sleep(2 * time.Millisecond)
	wg.Add(1)
	go func() {
		defer wg.Done()
		codes[1] = postJSONWithCookie(r, "/api/auth/change-password", bodies[1], session).Code
	}()
	wg.Wait()

	auth := app.currentAuth()
	if auth.VerifyPassword("bravo-123456") {
		// 两路都生效：第二路在锁内等到第一路完成，旧密码 alpha 校验通过。
		if codes[0] != http.StatusOK || codes[1] != http.StatusOK {
			t.Fatalf("两路改密都应成功，codes=%v", codes)
		}
		if auth.VerifyPassword("alpha-123456") {
			t.Fatal("最终密码应为 bravo，alpha 不应残留有效")
		}
		if auth.VerifyPassword("start-123456") {
			t.Fatal("初始密码不应残留有效（丢更新或旧快照覆盖）")
		}
	} else if auth.VerifyPassword("alpha-123456") {
		// 仅第一路生效：第二路在第一路完成前以 alpha 校验失败（401），
		// 这是可接受的串行结果——关键是不能出现 start 仍有效或最终态撕裂。
		if codes[0] != http.StatusOK {
			t.Fatalf("第一路应成功，codes=%v", codes)
		}
		if auth.VerifyPassword("start-123456") {
			t.Fatal("初始密码不应残留有效（丢更新）")
		}
	} else {
		t.Fatalf("并发改密最终态撕裂：start/alpha/bravo 均不匹配，codes=%v", codes)
	}
	// 落盘与内存一致（无锁覆盖时磁盘会与内存不一致）。
	loaded, err := LoadAuth(filepath.Dir(app.configPath))
	if err != nil {
		t.Fatalf("LoadAuth 失败: %v", err)
	}
	if loaded.PasswordHash != auth.PasswordHash {
		t.Fatal("磁盘凭据与内存不一致（改密丢更新已落盘）")
	}
}

// TestChangePasswordOldPasswordThrottled 锁定改密旧密码复用登录限流：
// 同一来源连续猜错旧密码达到阈值后，后续请求 429 且不跑旧密码校验。
func TestChangePasswordOldPasswordThrottled(t *testing.T) {
	restoreGlobalConfig(t)
	config.GlobalConfig = &config.Config{APIKey: "k"}
	app, _ := newAuthTestApp(t)
	if err := app.currentAuth().SetPassword("start-123456"); err != nil {
		t.Fatalf("SetPassword 失败: %v", err)
	}
	app.authMu.Lock()
	a := *app.auth
	a.Initialized = true
	app.auth = &a
	app.authMu.Unlock()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/api/auth/login", app.handleLogin)
	r.POST("/api/auth/change-password", app.handleChangePassword)
	session := loginAndGetCookie(t, app, r, "start-123456")

	doChange := func(old string) int {
		req := httptest.NewRequest(http.MethodPost, "/api/auth/change-password",
			strings.NewReader(`{"oldPassword":"`+old+`","newPassword":"bravo-123456"}`))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = "10.8.8.8:1234"
		req.AddCookie(&http.Cookie{Name: SessionCookieName, Value: session})
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w.Code
	}
	for i := 0; i < loginThrottleMaxFailures; i++ {
		if code := doChange("wrong-old-123"); code != http.StatusUnauthorized {
			t.Fatalf("第 %d 次猜错旧密码应 401，实际 %d", i+1, code)
		}
	}
	if code := doChange("start-123456"); code != http.StatusTooManyRequests {
		t.Fatalf("限流后正确旧密码也应 429（不跑校验），实际 %d", code)
	}
}

// TestShareSaveFailureReturns500 锁定分享写失败回 500 且内存回滚：
// shares.json 路径被目录占住时 Create/Toggle/Delete 必须报错且不改变内存态。
func TestShareSaveFailureReturns500(t *testing.T) {
	restoreGlobalConfig(t)
	config.GlobalConfig = &config.Config{APIKey: "k", Groups: []config.GroupConfig{{Name: "grp"}}}
	s := newMemStore(t)
	sh, err := s.Create("grp", "n", time.Time{}, nil)
	if err != nil {
		t.Fatalf("前置 Create 失败: %v", err)
	}
	// 落盘失败注入：把 shares.json 变成目录（跨平台稳定的写失败构造）。
	if _, err := os.Stat(s.path); err == nil {
		os.Remove(s.path)
	}
	if err := os.Mkdir(s.path, 0o755); err != nil {
		t.Fatalf("占住 shares.json 失败: %v", err)
	}

	if _, err := s.Create("grp", "x", time.Time{}, nil); err == nil {
		t.Fatal("Create 落盘失败必须返回 error（修复前假报成功）")
	}
	if ok, err := s.Toggle(sh.ID, false); err == nil || ok {
		t.Fatalf("Toggle 落盘失败应返回 error 且不生效，ok=%v err=%v", ok, err)
	}
	if got, _ := s.Get(sh.ID); got == nil || !got.Enabled {
		t.Fatalf("Toggle 失败后 Enabled 应回滚为 true，实际 %+v", got)
	}
	if ok, err := s.Delete(sh.ID); err == nil || ok {
		t.Fatalf("Delete 落盘失败应返回 error 且不生效，ok=%v err=%v", ok, err)
	}
	if _, ok := s.Get(sh.ID); !ok {
		t.Fatal("Delete 失败后分享应仍在内存中（回滚）")
	}

	// 接口层：Toggle/Delete 写失败必须回 500，而不是 200 ok / 404。
	useTestStore(t, s)
	gin.SetMode(gin.TestMode)
	r := gin.New()
	app := &App{}
	r.POST("/api/shares/toggle", app.toggleShareHandler)
	r.POST("/api/shares/delete", app.deleteShareHandler)
	w := postJSON(r, "/api/shares/toggle", `{"id":"`+sh.ID+`","enabled":false}`)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("Toggle 接口落盘失败应回 500，实际 %d: %s", w.Code, w.Body.String())
	}
	w = postJSON(r, "/api/shares/delete", `{"id":"`+sh.ID+`"}`)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("Delete 接口落盘失败应回 500，实际 %d: %s", w.Code, w.Body.String())
	}
}

// TestShareLoadFailedRejectsToggleDelete 锁定 loadFailed 时 Toggle/Delete
// 一律拒绝，与 Create/Ensure/Prune 对齐（修复前只有 Create/Ensure/Prune 拒）。
func TestShareLoadFailedRejectsToggleDelete(t *testing.T) {
	s := newMemStore(t)
	sh, err := s.Create("grp", "n", time.Time{}, nil)
	if err != nil {
		t.Fatalf("前置 Create 失败: %v", err)
	}
	s.mu.Lock()
	s.loadFailed = true
	s.mu.Unlock()
	if ok, err := s.Toggle(sh.ID, false); err == nil || ok {
		t.Fatalf("loadFailed 时 Toggle 必须拒绝，ok=%v err=%v", ok, err)
	}
	if ok, err := s.Delete(sh.ID); err == nil || ok {
		t.Fatalf("loadFailed 时 Delete 必须拒绝，ok=%v err=%v", ok, err)
	}
	if got, _ := s.Get(sh.ID); got == nil || !got.Enabled {
		t.Fatalf("拒绝后内存态不应变化，实际 %+v", got)
	}
}

// TestSecretFilesPermissions0600 断言含密钥文件落盘权限为 0600：
// config.yaml（persistGeneratedSecret）与 shares.json（share save）。
// Windows 文件权限语义不同，跳过并注明（POSIX CI 上仍断言）。
func TestSecretFilesPermissions0600(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 平台文件权限语义与 POSIX 不同，跳过 0600 断言（CI Linux 上执行）")
	}
	// shares.json 经真实 save 路径落盘后权限应为 0600。
	s := newMemStore(t)
	if _, err := s.Create("grp", "n", time.Time{}, nil); err != nil {
		t.Fatalf("Create 失败: %v", err)
	}
	assertPerm0600(t, s.path)
	// config.yaml 经 persistGeneratedSecret 落盘后权限应为 0600。
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfg, []byte("api-key: ''\n"), 0o644); err != nil {
		t.Fatalf("写种子配置失败: %v", err)
	}
	app := &App{configPath: cfg}
	app.persistGeneratedSecret("genkey123456", ensureAPIKeyPersisted)
	info, err := os.Stat(cfg)
	if err != nil {
		t.Fatalf("读 config.yaml 失败: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("config.yaml 权限应为 0600，实际 %o", perm)
	}
}

func assertPerm0600(t *testing.T, path string) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("读 %s 失败: %v", path, err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("%s 权限应为 0600，实际 %o", path, perm)
	}
}
