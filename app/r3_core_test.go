package app

// 第三轮核心进程回归：D2 迁移 changed 门控、D5 Shutdown 生命周期、
// D6 关闭预算与限时关闭 watcher、C1 单组检测同步 claim。

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/config"
	"github.com/fsnotify/fsnotify"
	"github.com/gin-gonic/gin"
)

// stripGoLineComments 去掉整行注释，源码锚断言只看真实代码，避免被注释里的
// 关键词误判（例如注释解释「不在此 os.Exit」）。
func stripGoLineComments(src string) string {
	var b strings.Builder
	for _, line := range strings.Split(src, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "//") {
			continue
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	return b.String()
}

// D2：配置里只有注释 `# append-original-name: 说明` 时，迁移不得视为有改动，
// 因此 mtime 不变、不生成 .bak、内容不变。
func TestR3MigrateCommentOnlyDeadKeySkipsWrite(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	orig := "api-key: k\nspeed-test-url: \"random\"\n# append-original-name: 说明\n"
	if err := os.WriteFile(cfgPath, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Unix(1700000000, 0)
	if err := os.Chtimes(cfgPath, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}

	app := New("", "", cfgPath)
	if err := app.migrateConfig(); err != nil {
		t.Fatalf("migrateConfig 失败: %v", err)
	}

	fi, err := os.Stat(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if !fi.ModTime().Equal(oldTime) {
		t.Errorf("仅注释命中死键时不得写盘：mtime 期望 %v 实际 %v", oldTime, fi.ModTime())
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), ".bak") {
			t.Errorf("无实际改动时不得轮换备份，实际出现 %q", e.Name())
		}
	}
	got, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != orig {
		t.Errorf("内容不得变化：期望 %q 实际 %q", orig, string(got))
	}
}

// D2 对照：真实死键行仍会被删除并写盘。
func TestR3MigrateRealDeadKeyStillWrites(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	orig := "api-key: k\nspeed-test-url: \"random\"\nappend-original-name: true\n"
	if err := os.WriteFile(cfgPath, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}
	app := New("", "", cfgPath)
	if err := app.migrateConfig(); err != nil {
		t.Fatalf("migrateConfig 失败: %v", err)
	}
	got, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(got), "append-original-name:") {
		t.Errorf("死键行应被删除，实际内容 %q", string(got))
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	bak := 0
	for _, e := range entries {
		if strings.Contains(e.Name(), ".bak") {
			bak++
		}
	}
	if bak == 0 {
		t.Error("真实改动写盘前应留备份，实际没有 .bak")
	}
}

// D5：Shutdown 的首遍结果存到 App，后到调用者拿到同一错误；关闭流程只跑一遍。
func TestR3ShutdownErrorSharedAcrossCallers(t *testing.T) {
	origClose := watcherClose
	sentinel := errors.New("watcher close boom")
	watcherClose = func(*fsnotify.Watcher) error { return sentinel }
	t.Cleanup(func() { watcherClose = origClose })

	app := New("", "", filepath.Join(t.TempDir(), "config.yaml"))
	app.watcher = &fsnotify.Watcher{}
	var cancelCalls atomic.Int32
	app.watcherCancel = func() { cancelCalls.Add(1) }

	err1 := app.Shutdown()
	if !errors.Is(err1, sentinel) {
		t.Fatalf("首遍 Shutdown 应返回 watcher 关闭错误，实际 %v", err1)
	}
	if err1 == nil || !strings.Contains(err1.Error(), "关闭配置监听器失败") {
		t.Fatalf("首遍 Shutdown 错误应标明关闭配置监听器失败，实际 %v", err1)
	}

	err2 := app.Shutdown()
	if !errors.Is(err2, sentinel) {
		t.Fatalf("后到调用者应拿到同一关闭错误，实际 %v", err2)
	}
	if got := cancelCalls.Load(); got != 1 {
		t.Fatalf("关闭流程应只执行一次（watcherCancel 调用 %d 次）", got)
	}
}

// D5 源码锚：ShutdownHook 不得 os.Exit（否则抢在 Run defer 清理前退出），
// 也不得在 hook 返回时取消兜底；Shutdown 必须把首遍结果存到 App。
func TestR3ShutdownHookDoesNotExitBeforeRunCleanup(t *testing.T) {
	raw, err := os.ReadFile("app.go")
	if err != nil {
		t.Fatal(err)
	}
	src := stripGoLineComments(string(raw))

	start := strings.Index(src, "utils.ShutdownHook = func()")
	if start < 0 {
		t.Fatal("找不到 ShutdownHook 注册")
	}
	relEnd := strings.Index(src[start:], "utils.SetupSignalHandler(&")
	if relEnd < 0 {
		t.Fatal("找不到 SetupSignalHandler，无法界定 hook 区段")
	}
	hook := src[start : start+relEnd]
	if strings.Contains(hook, "os.Exit(") {
		t.Fatal("ShutdownHook 不得 os.Exit：会抢在 Run defer 清理前退出，留下截断状态")
	}
	if !strings.Contains(hook, "app.Shutdown()") {
		t.Fatal("ShutdownHook 应调用 app.Shutdown()")
	}
	if strings.Contains(src, "ShutdownDoneHook = func") {
		t.Fatal("不得在 hook 返回时取消兜底：Run defer 清理窗口仍需 8s 兜底")
	}

	i := strings.Index(src, "func (app *App) Shutdown() error {")
	if i < 0 {
		t.Fatal("找不到 Shutdown")
	}
	body := src[i:]
	if j := strings.Index(body, "\nfunc "); j >= 0 {
		body = body[:j]
	}
	if !strings.Contains(body, "app.shutdownErr = app.shutdownOnceBody()") ||
		!strings.Contains(body, "return app.shutdownErr") {
		t.Fatal("Shutdown 错误必须存到 App 供所有调用者返回")
	}
}

// D6 行为：阻塞 closer 必须在剩余预算到期后返回超时错误，不能挂死调用方。
func TestR3CloseWithDeadlineReturnsOnBlockingCloser(t *testing.T) {
	release := make(chan struct{})
	defer close(release)

	start := time.Now()
	err := closeWithDeadline("测试 closer", func() error {
		<-release
		return nil
	}, time.Now().Add(60*time.Millisecond))
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("阻塞 closer 应在预算到期后返回超时错误，实际 nil")
	}
	if !strings.Contains(err.Error(), "关闭超时") {
		t.Fatalf("错误应说明关闭超时，实际 %v", err)
	}
	if elapsed > time.Second {
		t.Fatalf("阻塞 closer 必须限时返回，实际耗时 %s", elapsed)
	}
}

// D6 源码锚：deadline 必须在 shutdownOnceBody 入口、Flush 之前起算；
// watcher.Close 必须走受 deadline 约束的 closeWatcher，且 helper 内有
// goroutine+select 等待结构。
func TestR3ShutdownDeadlineCoversFlushAndWatcher(t *testing.T) {
	raw, err := os.ReadFile("app.go")
	if err != nil {
		t.Fatal(err)
	}
	src := stripGoLineComments(string(raw))

	i := strings.Index(src, "func (app *App) shutdownOnceBody() error {")
	if i < 0 {
		t.Fatal("找不到 shutdownOnceBody")
	}
	body := src[i:]
	if j := strings.Index(body, "\nfunc "); j >= 0 {
		body = body[:j]
	}
	dIdx := strings.Index(body, "shutdownDeadline := time.Now().Add(shutdownTimeout)")
	fIdx := strings.Index(body, "GetShareStore().Flush()")
	if dIdx < 0 || fIdx < 0 || dIdx > fIdx {
		t.Fatalf("shutdownDeadline 必须在入口、Flush 之前起算：deadline=%d flush=%d", dIdx, fIdx)
	}
	if !strings.Contains(body, "closeWatcher(shutdownDeadline)") {
		t.Fatal("watcher.Close 必须走受剩余 deadline 约束的 closeWatcher")
	}
	if strings.Contains(body, "lastErr = app.watcher.Close()") {
		t.Fatal("不得继续无界等待 watcher.Close")
	}

	ci := strings.Index(src, "func closeWithDeadline(")
	if ci < 0 {
		t.Fatal("找不到 closeWithDeadline")
	}
	cb := src[ci:]
	if j := strings.Index(cb, "\nfunc "); j >= 0 {
		cb = cb[:j]
	}
	for _, anchor := range []string{"go func()", "select {", "time.NewTimer"} {
		if !strings.Contains(cb, anchor) {
			t.Fatalf("closeWithDeadline 应以 goroutine+select+定时器实现，缺少 %q", anchor)
		}
	}
}

// r3GroupCheckRouter 是独立的小路由装配，避免依赖其他测试文件的 helper。
func r3GroupCheckRouter(app *App) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/api/groups/:name/check", app.triggerGroupCheckHandler)
	return r
}

// C1：checking=true 时 POST 必须 409，且不得启动检测。
func TestR3GroupCheckHandlerCheckingReturns409(t *testing.T) {
	restoreConfigForTest(t)
	config.Store(&config.Config{Groups: []config.GroupConfig{{Name: "g1"}}})

	app := &App{}
	app.checking.Store(true)
	t.Cleanup(func() { app.checking.Store(false) })

	r := r3GroupCheckRouter(app)
	req := httptest.NewRequest(http.MethodPost, "/api/groups/g1/check", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusConflict {
		t.Fatalf("checking=true 时 POST 应 409，实际 %d body=%s", w.Code, w.Body.String())
	}
}

// C1：启动前错误（应用正在关闭）必须 500，且不得占用 checking。
func TestR3GroupCheckHandlerPreStartErrorsReturn500(t *testing.T) {
	// 「配置未加载」的 nil 态已由快照访问器消除（Current 永远返回非 nil）：
	// 零值配置下该组不存在，自然落到 404，不再有 500 分支。
	t.Run("config-zero", func(t *testing.T) {
		restoreConfigForTest(t)
		config.Store(nil)
		app := &App{}
		r := r3GroupCheckRouter(app)
		req := httptest.NewRequest(http.MethodPost, "/api/groups/g1/check", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusNotFound {
			t.Fatalf("零值配置下未知组应 404，实际 %d body=%s", w.Code, w.Body.String())
		}
		if app.checking.Load() {
			t.Fatal("启动前错误不得占用 checking")
		}
	})

	t.Run("shutting-down", func(t *testing.T) {
		restoreConfigForTest(t)
		config.Store(&config.Config{Groups: []config.GroupConfig{{Name: "g1"}}})
		app := &App{}
		app.shuttingDown.Store(true)
		r := r3GroupCheckRouter(app)
		req := httptest.NewRequest(http.MethodPost, "/api/groups/g1/check", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusInternalServerError {
			t.Fatalf("应用关闭中应 500，实际 %d body=%s", w.Code, w.Body.String())
		}
		if app.checking.Load() {
			t.Fatal("启动前错误不得占用 checking")
		}
	})
}

// C1：并发两个 POST 必须恰有一个 200、一个 409（claim 同步生效）。
func TestR3GroupCheckHandlerConcurrentExactlyOneStarted(t *testing.T) {
	restoreConfigForTest(t)
	config.Store(&config.Config{Groups: []config.GroupConfig{{Name: "g1"}}})

	app := &App{}
	release := make(chan struct{})
	hookEntered := make(chan struct{})
	hookDone := make(chan struct{})
	oldHook := groupCheckRunForTest
	var once sync.Once
	groupCheckRunForTest = func(a *App, name string) error {
		once.Do(func() { close(hookEntered) })
		<-release
		close(hookDone)
		return nil
	}
	t.Cleanup(func() {
		groupCheckRunForTest = oldHook
		app.checking.Store(false)
	})

	r := r3GroupCheckRouter(app)
	codes := make(chan int, 2)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			req := httptest.NewRequest(http.MethodPost, "/api/groups/g1/check", nil)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			codes <- w.Code
		}()
	}
	close(start)
	wg.Wait()
	close(codes)

	select {
	case <-hookEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("成功抢占后应异步启动检测")
	}
	close(release)
	select {
	case <-hookDone:
	case <-time.After(2 * time.Second):
		t.Fatal("放行后检测替身未返回")
	}

	counts := map[int]int{}
	for code := range codes {
		counts[code]++
	}
	if counts[http.StatusOK] != 1 || counts[http.StatusConflict] != 1 {
		t.Fatalf("并发两 POST 应恰一 200 一 409，实际 %+v", counts)
	}
	if !app.checking.Load() {
		t.Fatal("抢占后 checking 应保持 true（由 runGroupCheck 释放）")
	}
}
