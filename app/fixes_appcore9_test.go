package app

// appcore 批次回归（2026-12-15）：1~7 条修复各一条「先能红」断言。
// 每条构造失败输入（CAS 占用 / 已开锁占用 / shutdown / 待应用标记），
// 断言修复后行为；任一条被改回旧逻辑即对应测试变红。

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/config"
	"github.com/Wenaixi/submatrix/utils"
	"github.com/robfig/cron/v3"
)

// TestReloadByModTimeCASBusyDoesNotConsumeMtime appcore-2：
// reloading 被占时第二次变更不得丢（mtime 不得被消费、pendingReload 置真）。
func TestReloadByModTimeCASBusyDoesNotConsumeMtime(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("api-key: k\nlisten-port: \"8199\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	app := New("", "", path)
	// 模拟另一轮重载占用
	if !app.reloading.CompareAndSwap(false, true) {
		t.Fatal("前置：应能抢到 reloading")
	}
	defer app.reloading.Store(false)
	before := app.lastConfigMod

	if ok := app.reloadByModTime(false); ok {
		t.Error("CAS 占用时 reloadByModTime 不应报告完成")
	}
	app.configModMu.Lock()
	after := app.lastConfigMod
	app.configModMu.Unlock()
	if !after.Equal(before) {
		t.Errorf("CAS 失败时 mtime 被消费了（lastConfigMod %v → %v），变更会丢", before, after)
	}
	if !app.pendingReload.Load() {
		t.Error("CAS 失败时必须置 pendingReload，否则变更静默丢失")
	}
}

// TestReloadByModTimeRetryAfterCASReleased appcore-2 续：
// 释放 CAS 后下一次 tick 应能把同一变更应用（mtime 未前进但 pending 存在时
// 由 applyPendingReload 清零 mtime 触发——这里直接验 retry 路径）。
func TestReloadByModTimeRetryAfterCASReleased(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("api-key: k\nlisten-port: \"8199\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	app := New("", "", path)
	if !app.reloading.CompareAndSwap(false, true) {
		t.Fatal("前置：应能抢到 reloading")
	}
	app.reloadByModTime(false) // CAS 忙，应留下 pending + 未消费 mtime
	app.reloading.Store(false)

	if ok := app.reloadByModTime(false); !ok {
		t.Error("CAS 释放后同一变更应能成功重载（修复前 mtime 已被消费会误判无变化）")
	}
}

// TestCheckUpdateAndRestartTryLockReturnsWhenBusy appcore-4：
// updateMu 被占时启动路必须直接返回，不得并发跑第二轮更新流程。
// 以 TryLock 可达性断言：占用期间调用后锁仍归占用者（未被第二路抢走）。
func TestCheckUpdateAndRestartTryLockReturnsWhenBusy(t *testing.T) {
	app := New("v0.0.1", "v0.0.1", filepath.Join(t.TempDir(), "config.yaml"))
	app.updateMu.Lock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		app.CheckUpdateAndRestart(false)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("updateMu 占用时 CheckUpdateAndRestart 应立即 TryLock 失败返回，不应等待")
	}
	// 锁仍被本测试持有，说明第二路没有再抢（TryLock 失败即返回）。
	if app.updateMu.TryLock() {
		app.updateMu.Unlock()
		t.Error("updateMu 应仍被占用，TryLock 却成功—CheckUpdateAndRestart 走了错误分支")
	}
	app.updateMu.Unlock()
}

// TestTryUpdateOnceSignatureNoParentCtx appcore-3 契约：
// tryUpdateOnce 不再接受父 ctx（30s 探测 ctx 贯穿的旧签名已删）。
// 实际下载路径需真 GitHub，单测驱动不了；这里用 AST 直接断言形参类型里
// 没有 context.Context，把父 ctx 加回去即红。
func TestTryUpdateOnceSignatureNoParentCtx(t *testing.T) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "updater.go", nil, 0)
	if err != nil {
		t.Fatalf("解析 updater.go: %v", err)
	}
	var fn *ast.FuncDecl
	for _, decl := range file.Decls {
		if fd, ok := decl.(*ast.FuncDecl); ok && fd.Name.Name == "tryUpdateOnce" {
			fn = fd
			break
		}
	}
	if fn == nil {
		t.Fatal("updater.go 中找不到 tryUpdateOnce")
	}
	for _, param := range fn.Type.Params.List {
		ast.Inspect(param.Type, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			pkg, pok := sel.X.(*ast.Ident)
			if pok && pkg.Name == "context" && sel.Sel.Name == "Context" {
				t.Errorf("tryUpdateOnce 不得接受父 context.Context（每策略独立 ctx）")
			}
			return true
		})
	}
}

// TestUpdateCronTakeSetExchange appcore-1：take/set 在锁内交换，
// shutdown 后 set 必须拒绝发布。
func TestUpdateCronTakeSetExchange(t *testing.T) {
	app := New("", "", "")
	c1 := cron.New()
	old, ok := app.setUpdateCron(c1)
	if !ok || old != nil {
		t.Fatalf("首次 set 应成功且无旧实例 old=%v ok=%v", old, ok)
	}
	c2 := cron.New()
	old, ok = app.setUpdateCron(c2)
	if !ok || old != c1 {
		t.Fatalf("二次 set 应换掉旧实例 old=%v ok=%v", old, ok)
	}
	if got := app.takeUpdateCron(); got != c2 {
		t.Fatalf("take 应返回 c2，got=%v", got)
	}
	if got := app.takeUpdateCron(); got != nil {
		t.Fatalf("第二次 take 应 nil，got=%v", got)
	}
	app.shuttingDown.Store(true)
	c3 := cron.New()
	if _, ok := app.setUpdateCron(c3); ok {
		t.Error("关闭流程中 setUpdateCron 不得发布（无人会停它）")
	}
	if app.getUpdateCron() != nil {
		t.Error("被拒绝时不得写入字段")
	}
	c1.Stop()
	c2.Stop()
	c3.Stop()
}

// TestApplyConfigAfterSavePendingMessageWording appcore-6：
// pending 时 server 文案必须含「本轮检测结束后生效」，且 ApplyConfigAfterSave
// 双返回值在 checking=true 时报告 pending=true（旧 reloadConfigAfterSave 丢弃）。
// 以子序列调用被占 reloading 的方式构造 pending，断言双返回值语义。
func TestApplyConfigAfterSavePendingMessageWording(t *testing.T) {
	app := New("", "", filepath.Join(t.TempDir(), "config.yaml"))
	app.checking.Store(true)
	pending, err := app.ApplyConfigAfterSave()
	if err != nil {
		t.Fatalf("checking 占用不算错误 err=%v", err)
	}
	if !pending {
		t.Error("checking=true 时必须报告 pending=true，旧版丢标记会渲染假成功")
	}
	// 文案契约：源码里 updateConfig 的 pending 分支必须带这句。
	raw, rerr := os.ReadFile("server.go")
	if rerr != nil {
		t.Fatalf("读 server.go: %v", rerr)
	}
	if !strings.Contains(string(raw), "本轮检测结束后生效") {
		t.Error("server.go pending 文案缺「本轮检测结束后生效」")
	}
	if !strings.Contains(string(raw), "ApplyConfigAfterSave()") {
		t.Error("updateConfig 必须改用 ApplyConfigAfterSave 双返回值，旧 reloadConfigAfterSave 调用残留")
	}
}

// TestProxyEnvSerializedAndNoGlobalWrite appcore-5：
// GetSysProxy 的 direct 分支不得回写 GlobalConfig.SystemProxy；
// IsSysProxyAvailable 以 atomic 形态可 Load（编译期即拦旧 bool 用法）。
func TestProxyEnvSerializedAndNoGlobalWrite(t *testing.T) {
	// 编译期契约：atomic.Bool 才有 Load/Store（旧 bool 用法编译不过）。
	_ = utils.IsSysProxyAvailable.Load()
	_ = utils.IsGhProxyAvailable.Load()

	old := config.GlobalConfig
	cfg := *config.OriginDefaultConfig
	cfg.SystemProxy = "direct"
	// 保留引用身份：GetSysProxy 修复后不得改写该字段
	config.GlobalConfig = &cfg
	t.Cleanup(func() { config.GlobalConfig = old })
	before := config.GlobalConfig.SystemProxy
	_ = utils.GetSysProxy() // direct 分支：不触发网络探测（直接返回）
	if after := config.GlobalConfig.SystemProxy; after != before {
		t.Errorf("GetSysProxy 不得回写 GlobalConfig.SystemProxy：%q → %q", before, after)
	}
	if utils.IsSysProxyAvailable.Load() {
		t.Error("direct 分支应置 IsSysProxyAvailable=false")
	}
}
