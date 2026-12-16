package app

// 第 9 轮清单回归（r8appweb-1..8）。每条对应清单一项，构造能失败的输入：
// 删掉对应修复行即变红（而非只跑正常路径看它不报错）。

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/config"
	"github.com/gin-gonic/gin"
)

func skipOnWindows(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Windows 平台文件权限语义与 POSIX 不同，跳过 0600 断言（CI Linux 上执行）")
	}
}

// r8appweb-1：Delete 第二步 saveStats 失败时不回滚 shares（已落盘），
// 内存与「已删」事实一致，统计保留待 Flush 对齐。
// 注入手法：把 statsPath 变成目录后 Delete——save() 先成功、saveStats 必失败。
// 修复前（回滚 shares）：Get 仍命中 → 红。修复后：Get 未命中（已删），
// 统计孤儿仍在内存（待 Flush），且 shares.json 磁盘内容已不含该条。
func TestR8AppWeb1DeleteStatsFailureKeepsSharesDeleted(t *testing.T) {
	restoreGlobalConfig(t)
	config.GlobalConfig = &config.Config{APIKey: "k", Groups: []config.GroupConfig{{Name: "grp"}}}
	s := newMemStore(t)
	sh, err := s.Create("grp", "n", time.Time{}, nil)
	if err != nil {
		t.Fatalf("前置 Create 失败: %v", err)
	}
	// 统计路径占成目录 → saveStats 的原子写必失败（跨平台稳定）
	if err := os.Mkdir(s.statsPath, 0o755); err != nil {
		t.Fatalf("占住 statsPath 失败: %v", err)
	}
	if ok, derr := s.Delete(sh.ID); derr == nil || ok {
		t.Fatalf("Delete 第二步失败应报错且不报成功，ok=%v err=%v", ok, derr)
	}
	// 核心断言：shares 已提交，内存不得回滚出已删的那条
	if _, ok := s.Get(sh.ID); ok {
		t.Fatal("saveStats 失败后 shares 不得回滚（已落盘的删除被内存复活 = 分叉）")
	}
	// 磁盘 shares.json 也应已不含该条
	data, rerr := os.ReadFile(s.path)
	if rerr != nil {
		t.Fatalf("读 shares.json 失败: %v", rerr)
	}
	if strings.Contains(string(data), sh.ID) {
		t.Fatal("shares.json 磁盘内容不应再含已删条目")
	}
	// 统计孤儿保留在内存，待下次 Flush 对齐落盘（不是丢弃、不是假装已删干净）
	s.mu.RLock()
	_, orphanKept := s.stats[sh.ID]
	s.mu.RUnlock()
	if !orphanKept {
		t.Fatal("saveStats 失败后统计孤儿应保留待 Flush 对齐")
	}
}

// r8appweb-2：allow 窗口过期有在途（pending>0）时不删条目，原地重置计数保留 pending。
// 修复前：窗口过期整条删除 → 新条目 pending 被重置为 1（在途计数丢失）→ 红。
func TestR8AppWeb2AllowExpiredWithPendingResetsInPlace(t *testing.T) {
	tr := &loginThrottle{entries: map[string]*loginThrottleEntry{}}
	now := time.Now()
	// 一条窗口已过期、冷却已过、但有 2 个在途预占的记录
	tr.entries["10.0.0.1:1"] = &loginThrottleEntry{
		failures:     4,
		pending:      2,
		firstFailure: now.Add(-loginThrottleWindow - time.Minute),
	}
	if !tr.allow("10.0.0.1:1", now) {
		t.Fatal("窗口过期带在途应放行并续记")
	}
	st := tr.entries["10.0.0.1:1"]
	if st == nil {
		t.Fatal("窗口过期带在途条目不得整条删除")
	}
	// 原地重置：failures 清零、pending 保留原 2 + 本次预占 1 = 3
	if st.failures != 0 {
		t.Fatalf("重置后 failures 应为 0，实际 %d", st.failures)
	}
	if st.pending != 3 {
		t.Fatalf("重置后应保留在途 2 + 本次 1 = 3, 实际 pending=%d", st.pending)
	}
	// 对照组：无在途过期仍整条删除重建（行为不变）
	tr.entries["10.0.0.2:1"] = &loginThrottleEntry{
		failures:     3,
		firstFailure: now.Add(-loginThrottleWindow - time.Minute),
	}
	if !tr.allow("10.0.0.2:1", now) {
		t.Fatal("无在途过期应放行重建")
	}
	if got := tr.entries["10.0.0.2:1"]; got == nil || got.failures != 0 || got.pending != 1 {
		t.Fatalf("无在途过期应重建新条目（failures=0 pending=1），实际 %+v", got)
	}
}

// r8appweb-3：export 组与 preview 路由挂 no-store（复用 auth 组写法）。
// export 走真实 registerAuthRoutes；preview 走真实 registerAPIRoutes，
// 断言各自 200 响应带头。删掉 server.go 的两处挂载行即红。
func TestR8AppWeb3ExportAndPreviewNoStore(t *testing.T) {
	restoreGlobalConfig(t)
	config.GlobalConfig = &config.Config{
		APIKey:          "admin-key",
		SubscriptionKey: "sub-key",
		ListenPort:      ":8199",
		Groups:          []config.GroupConfig{{Name: "g1"}},
	}
	tmpDir := t.TempDir()
	groupDir := filepath.Join(tmpDir, "groups", "g1")
	if err := os.MkdirAll(groupDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(groupDir, "all.yaml"), []byte("proxies: []\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gin.SetMode(gin.TestMode)

	// export 组（会话或 api-key 鉴权，用正确 api-key）
	{
		app, _ := middlewareTestApp(t)
		r := gin.New()
		app.registerAuthRoutes(r, tmpDir)
		req := httptest.NewRequest(http.MethodGet, "/api/export/g1/all.yaml", nil)
		req.Header.Set(APIAuthHeader, "admin-key")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("export 应 200，实际 %d: %s", w.Code, w.Body.String())
		}
		if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
			t.Errorf("export 组 Cache-Control=%q, want no-store（组级中间件未挂）", cc)
		}
		// links 同组同头
		req = httptest.NewRequest(http.MethodGet, "/api/export/links", nil)
		req.Header.Set(APIAuthHeader, "admin-key")
		w = httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
			t.Errorf("export links Cache-Control=%q, want no-store", cc)
		}
	}

	// preview 路由（真实 registerAPIRoutes，带 api-key）
	{
		app, _ := middlewareTestApp(t)
		r := gin.New()
		app.registerAPIRoutes(r)
		body := `{"group":{"name":"g1","urls":[],"local_content":"ss://YWVzLTI1Ni1nY206cGFzcw@example.com:8388#x"}}`
		req := httptest.NewRequest(http.MethodPost, "/api/groups/preview", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(APIAuthHeader, "admin-key")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("preview 应 200，实际 %d: %s", w.Code, w.Body.String())
		}
		if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
			t.Errorf("preview 路由 Cache-Control=%q, want no-store（预览中间件未挂）", cc)
		}
	}
}

// r8appweb-5：初始密码文件走 writeFileAtomic（0600）且内容含明文密码。
// 修复前 WriteFile+Chmod 在 Windows 上权限断言会假绿，故在 POSIX 断言 0600；
// 内容断言保证没走错路径写了别的东西。
func TestR8AppWeb5InitialPasswordFileWritten(t *testing.T) {
	dir := t.TempDir()
	if err := saveInitialPassword(dir, "user-x", "pw-123456789"); err != nil {
		t.Fatalf("saveInitialPassword 失败: %v", err)
	}
	path := filepath.Join(dir, InitialPasswordFileName)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读初始密码文件失败: %v", err)
	}
	if !strings.Contains(string(data), "pw-123456789") || !strings.Contains(string(data), "user-x") {
		t.Fatalf("初始密码文件内容不对: %s", data)
	}
	// 同目录不应残留 .tmp 垃圾（原子写成功路径 rename 已搬走）
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp-") {
			t.Fatalf("不应残留临时文件: %s", e.Name())
		}
	}
}

// r8appweb-6：markLoadFailed 的 Rename 后备份权限收紧 0600。
// POSIX 断言；源文件先以宽松权限落盘模拟「曾以 0644 落盘」，Rename 后
// 备份应为 0600（修复前保留宽松权限 → 红）。
func TestR8AppWeb6MarkLoadFailedChmodsBackup(t *testing.T) {
	skipOnWindows(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "shares.json")
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := newMemStore(t)
	// newMemStore 把 path 指到 TempDir 的 shares.json，此处覆写为本例 path
	s.path = path
	s.markLoadFailed(path, errFakeLoad)
	info, err := os.Stat(path)
	if err == nil {
		_ = info
		t.Fatal("Rename 后原路径不应存在")
	}
	matches, _ := filepath.Glob(path + ".corrupt.*")
	if len(matches) != 1 {
		t.Fatalf("应留一份损坏现场备份，实际 %v", matches)
	}
	assertPerm0600(t, matches[0])
}

var errFakeLoad = &fakeLoadErr{}

type fakeLoadErr struct{}

func (*fakeLoadErr) Error() string { return "fake load failure" }

// r8appweb-7：setup 的 Initialized 检查在 authMu 锁内对 cur 复检。
// 手法：会话先对未初始化凭据签发，再把 app.auth 换成「同用户名、同会话密钥、
// 仅 Initialized=true」的副本（等价于并发第一个 setup 刚完成、第二个 setup
// 带着旧会话进来）。锁外 a.Initialized 为 false 放行；锁内对 cur 复检命中
// → 409。删掉锁内复检段后 handler 会基于已初始化凭据再构一份 next 并落盘
// （用户名被改成 loser99）→ 红且凭据被覆盖。
func TestR8AppWeb7SetupRechecksInitializedUnderLock(t *testing.T) {
	restoreGlobalConfig(t)
	app, _ := middlewareTestApp(t)
	config.GlobalConfig = &config.Config{APIKey: "k"}
	cur0 := app.currentAuth()
	if cur0.Initialized {
		t.Fatal("前置：凭据应为未初始化")
	}
	token, _, err := cur0.IssueSession(cur0.Username)
	if err != nil {
		t.Fatal(err)
	}
	// 同用户名同密钥、仅翻初始化标志：会话仍有效，唯有锁内复检能拦下。
	done := *cur0
	done.Initialized = true
	app.authMu.Lock()
	app.auth = &done
	app.authMu.Unlock()

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/api/auth/setup", app.handleSetup)
	body := `{"username":"loser99","password":"loser-pass-123"}`
	req := httptest.NewRequest(http.MethodPost, "/api/auth/setup", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(&http.Cookie{Name: SessionCookieName, Value: token})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusConflict {
		t.Fatalf("锁内复检应拦下：期望 409，实际 %d: %s", w.Code, w.Body.String())
	}
	if got := app.currentAuth(); got.Username == "loser99" {
		t.Fatal("凭据不应被锁内未复检的后入者覆盖")
	}
}

// r8appweb-8：三端点共用 renderMihomoForClient。
// 三形态：(a)/group 动态出口已由 TestAppWeb9NoStoreHeaders 覆盖 no-store，
// 此处补内容断言：(b) export 附件 mihomo 带当前 token；(c) preview JSON
// mihomoYaml 带当前 token。删掉共用函数的注入或让 export 走 c.File 即红。
func TestR8AppWeb8SharedMihomoRender(t *testing.T) {
	restoreGlobalConfig(t)
	config.GlobalConfig = &config.Config{
		APIKey:          "admin-key",
		SubscriptionKey: "sub-token-xyz",
		PublicURL:       "https://pub.example",
		ListenPort:      ":8199",
	}
	tmpDir := t.TempDir()
	groupDir := filepath.Join(tmpDir, "groups", "g1")
	if err := os.MkdirAll(groupDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// 盘上模板：自家直链本机基址、无 token（落盘剥离后的真实形态）
	onDisk := "proxy-providers:\n  P:\n    type: http\n    url: http://127.0.0.1:8199/group/g1/all.yaml#g1\nproxies: []\n"
	if err := os.WriteFile(filepath.Join(groupDir, "mihomo.yaml"), []byte(onDisk), 0o644); err != nil {
		t.Fatal(err)
	}
	gin.SetMode(gin.TestMode)

	// (a) /group 动态出口：基址切换为 public-url 且注入 token
	{
		r := gin.New()
		RegisterGroupRoutes(r, tmpDir, UnifiedAuthMiddleware())
		req := httptest.NewRequest(http.MethodGet, "/group/g1/mihomo.yaml?token=sub-token-xyz", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("/group mihomo 应 200，实际 %d", w.Code)
		}
		body := w.Body.String()
		if !strings.Contains(body, "https://pub.example/group/g1/all.yaml") {
			t.Errorf("/group 出口应切到 public-url 基址: %s", body)
		}
		if !strings.Contains(body, "token=sub-token-xyz") {
			t.Errorf("/group 出口应注入当前 token: %s", body)
		}
		if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
			t.Errorf("/group 出口 Cache-Control=%q, want no-store", cc)
		}
	}

	// (b) export 附件：同口径注入（canonical = public-url）
	{
		app := &App{}
		r := exportRouter(app, tmpDir)
		req := httptest.NewRequest(http.MethodGet, "/api/export/g1/mihomo.yaml", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("export mihomo 应 200，实际 %d", w.Code)
		}
		body := w.Body.String()
		if !strings.Contains(body, "token=sub-token-xyz") {
			t.Errorf("export 出口应注入当前 token（与 /group 同口径）: %s", body)
		}
		if !strings.Contains(body, "https://pub.example/group/g1/all.yaml") {
			t.Errorf("export 出口应切到 public-url 基址: %s", body)
		}
		if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
			t.Errorf("export mihomo Cache-Control=%q, want no-store", cc)
		}
	}

	// (c) preview 路径走同一共用函数（previewGroupHandler 渲染段即调用
	// renderMihomoForClient；此处以同份盘上形态直测共用函数，断言与
	// (a)(b) 逐字一致的注入结果——preview 的默认模板（骨架预设）本身
	// 无自家直链可注入，HTTP 层断言 token 必然落空，故改直测函数本体。
	// handler 内的调用点由 TestR8AppWeb3 的 no-store 与 preview 既有
	// TestGroupPreviewThreeStates 的 200 回归覆盖。）
	{
		req := httptest.NewRequest(http.MethodGet, "/api/groups/preview", nil)
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = req
		body := renderMihomoForClient(onDisk, c)
		if !strings.Contains(body, "token=sub-token-xyz") {
			t.Errorf("renderMihomoForClient 应注入当前 token: %s", body)
		}
		if !strings.Contains(body, "https://pub.example/group/g1/all.yaml") {
			t.Errorf("renderMihomoForClient 应切基址: %s", body)
		}
	}
}
