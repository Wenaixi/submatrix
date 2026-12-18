package app

// appcore 第二批回归（2026-12-15）：8/10/11/12/15 各一条「先能红」断言。
// 每条构造失败输入（过期时间 / 钳制不一致 / 并发去重 / 坏配置 / 异步分支），
// 改回旧逻辑即对应测试变红。

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/check"
	"github.com/Wenaixi/submatrix/config"
)

// TestCalcNextResetTimeExpiredRecomputesFromNow appcore-8：
// 上次检测距今已超过一个周期时，下次重置不得落在过去，
// 也不得只钳到 now——须从 now 重算 base 之后的下一个周期（与 nextRunTime 同口径）。
// 修复前：base=CheckEndTime(过去 3 天前)+60 分钟仍在过去，直接返回过去时间。
func TestCalcNextResetTimeExpiredRecomputesFromNow(t *testing.T) {
	restoreGlobalConfig(t)
	oldEnd := check.GetCheckEndTime()
	t.Cleanup(func() { check.SetCheckEndTime(oldEnd) })

	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	check.SetCheckEndTime(now.Add(-72 * time.Hour))
	config.GlobalConfig = &config.Config{CheckInterval: 5} // 钳制后 60 分钟

	got := calcNextResetTime(now)
	if want := now.Add(60 * time.Minute); !got.Equal(want) {
		t.Errorf("过期时须从 now 重算：期望 %v 实际 %v", want, got)
	}
	if !got.After(now) {
		t.Errorf("下次重置必须在将来，实际 %v（now=%v）", got, now)
	}
}

// TestOnConfigChangeClampedIntervalNoRebuild appcore-10：
// app.interval 保存钳制值(60)，配置仍为 5 时两侧同口径比较应判定无变化，
// 不得重建 ticker（done 通道身份不变）。
// 修复前：60 != 5 每次重载都误判变化，走 setTimer 重建 done+ticker。
func TestOnConfigChangeClampedIntervalNoRebuild(t *testing.T) {
	restoreGlobalConfig(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("check-interval: 5\napi-key: k\nsubscription-key: sub-key-long-enough-1234\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	app := New("", "", path)
	app.timerMu.Lock()
	app.interval = clampCheckInterval(5) // 60，与启动口径一致
	app.done = make(chan struct{})
	beforeDone := app.done
	app.timerMu.Unlock()
	old := config.GlobalConfig
	_ = old

	if err := app.onConfigChange(); err != nil {
		t.Fatalf("onConfigChange 失败: %v（配置在临时目录，ensureCredentials 落盘失败只 Warn 不应升 Error）", err)
	}
	if app.interval != 60 {
		t.Errorf("钳制值应保持 60，实际 %d", app.interval)
	}
	app.timerMu.Lock()
	sameDone := app.done == beforeDone
	app.timerMu.Unlock()
	if !sameDone {
		t.Error("间隔钳制后无变化时不得重建定时器（done 已被替换）")
	}
}

// TestDetectSuccessNotifyDedupAtomic appcore-11：
// 去重检查与登记须在同一个 Lock…Unlock 临界区，且先登记再发通知。
//
// 局限说明：go-selfupdate 的 Release.version 未导出、无构造入口，零值
// Release{} 调 Version() 会 panic；SendNotifyDetectLatestRelease 也没有
// 可替换钩子，并发下「只发一次」无法在单元测试里直接观测。因此这里用
// go/parser AST（注释不计、不依赖字面量文本序）锁定结构：去重判断与
// version/time 登记都在首个 Unlock 之前的同一临界区，通知调用位于
// Unlock 之后，且登记赋值全函数恰一处。把登记挪回函数尾部或把通知
// 塞进锁内的旧写法都会变红。
func TestDetectSuccessNotifyDedupAtomic(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "updater.go", nil, 0)
	if err != nil {
		t.Fatalf("解析 updater.go: %v", err)
	}
	var fn *ast.FuncDecl
	for _, d := range f.Decls {
		if fd, ok := d.(*ast.FuncDecl); ok && fd.Name.Name == "detectSuccessNotify" {
			fn = fd
		}
	}
	if fn == nil {
		t.Fatal("找不到 detectSuccessNotify")
	}

	stmts := fn.Body.List
	lockIdx := -1
	for i, st := range stmts {
		es, ok := st.(*ast.ExprStmt)
		if !ok {
			continue
		}
		ce, ok := es.X.(*ast.CallExpr)
		if ok && batch2ExprString(ce.Fun) == "lastNotify.mu.Lock" {
			lockIdx = i
			break
		}
	}
	if lockIdx < 0 {
		t.Fatal("找不到 lastNotify.mu.Lock 调用")
	}
	if lockIdx+1 >= len(stmts) {
		t.Fatal("Lock 之后没有语句")
	}
	dedupIf, ok := stmts[lockIdx+1].(*ast.IfStmt)
	if !ok {
		t.Fatal("Lock 后首句必须是去重判断 if（判重与登记需同临界区）")
	}
	var condVersion, condTime, condSince bool
	ast.Inspect(dedupIf.Cond, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.SelectorExpr:
			switch batch2ExprString(x) {
			case "lastNotify.version":
				condVersion = true
			case "lastNotify.time":
				condTime = true
			}
		case *ast.CallExpr:
			if batch2ExprString(x.Fun) == "time.Since" {
				condSince = true
			}
		}
		return true
	})
	if !condVersion || !condTime || !condSince {
		t.Fatalf("去重条件不完整：version=%v time=%v time.Since=%v", condVersion, condTime, condSince)
	}
	// 去重命中分支必须解锁并 return（不能持锁退出，否则后续登记死锁）。
	var dedupUnlockPos, dedupReturnPos token.Pos
	ast.Inspect(dedupIf.Body, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.CallExpr:
			if batch2ExprString(x.Fun) == "lastNotify.mu.Unlock" && dedupUnlockPos == 0 {
				dedupUnlockPos = x.Pos()
			}
		case *ast.ReturnStmt:
			if dedupReturnPos == 0 {
				dedupReturnPos = x.Pos()
			}
		}
		return true
	})
	if dedupUnlockPos == 0 || dedupReturnPos == 0 || dedupReturnPos < dedupUnlockPos {
		t.Fatal("去重命中分支须先 Unlock 再 return")
	}

	// 去重 if 之后到首个 Unlock 之间必须完成 version 与 time 登记。
	unlockPos := token.Pos(0)
	regVersionPos := token.Pos(0)
	regTimePos := token.Pos(0)
	for i := lockIdx + 2; i < len(stmts); i++ {
		st := stmts[i]
		if as, ok := st.(*ast.AssignStmt); ok && len(as.Lhs) == 1 && len(as.Rhs) == 1 {
			switch batch2ExprString(as.Lhs[0]) {
			case "lastNotify.version":
				if batch2ExprString(as.Rhs[0]) == "latestVersion" {
					regVersionPos = as.Pos()
				}
			case "lastNotify.time":
				if ce, ok := as.Rhs[0].(*ast.CallExpr); ok && batch2ExprString(ce.Fun) == "time.Now" {
					regTimePos = as.Pos()
				}
			}
		}
		if es, ok := st.(*ast.ExprStmt); ok {
			if ce, ok := es.X.(*ast.CallExpr); ok && batch2ExprString(ce.Fun) == "lastNotify.mu.Unlock" {
				unlockPos = ce.Pos()
				break
			}
		}
	}
	if unlockPos == 0 {
		t.Fatal("Lock 后的登记段没有配对 Unlock")
	}
	if regVersionPos == 0 || regVersionPos > unlockPos {
		t.Fatal("lastNotify.version 登记必须发生在首个 Unlock 之前")
	}
	if regTimePos == 0 || regTimePos > unlockPos {
		t.Fatal("lastNotify.time 登记必须发生在首个 Unlock 之前")
	}

	// 登记赋值全函数恰一处（旧三段写法在锁外尾部还会再写一次）。
	versionAssigns, timeAssigns := 0, 0
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if as, ok := n.(*ast.AssignStmt); ok && len(as.Lhs) == 1 {
			switch batch2ExprString(as.Lhs[0]) {
			case "lastNotify.version":
				versionAssigns++
			case "lastNotify.time":
				timeAssigns++
			}
		}
		return true
	})
	if versionAssigns != 1 || timeAssigns != 1 {
		t.Fatalf("登记赋值应各恰一处：version=%d time=%d", versionAssigns, timeAssigns)
	}

	// 通知副作用必须在临界区之外、且在登记之后。
	notifyPositions := 0
	var earlyNotify bool
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if ce, ok := n.(*ast.CallExpr); ok && batch2ExprString(ce.Fun) == "utils.SendNotifyDetectLatestRelease" {
			notifyPositions++
			if ce.Pos() < unlockPos {
				earlyNotify = true
			}
		}
		return true
	})
	if notifyPositions == 0 {
		t.Fatal("找不到 SendNotifyDetectLatestRelease 调用")
	}
	if earlyNotify {
		t.Fatal("通知发送不得在 Lock…Unlock 临界区内")
	}
}

func batch2ExprString(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.Ident:
		return x.Name
	case *ast.SelectorExpr:
		return batch2ExprString(x.X) + "." + x.Sel.Name
	case *ast.ParenExpr:
		return batch2ExprString(x.X)
	case *ast.StarExpr:
		return "*" + batch2ExprString(x.X)
	}
	return ""
}

// TestMigrateConfigBadYAMLErrors appcore-12：
// 解析失败的配置必须显式返回 error，不得拿零值视图静默跑完全部迁移。
// 修复前：_ = yaml.Unmarshal 吞错后继续，若 needWrite 则可能覆写坏配置。
func TestMigrateConfigBadYAMLErrors(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	bad := "check-interval: [\n"
	if err := os.WriteFile(path, []byte(bad), 0o644); err != nil {
		t.Fatal(err)
	}
	app := New("", "", path)
	if err := app.migrateConfig(); err == nil {
		t.Fatal("坏 YAML 迁移必须返回 error，不得零值视图静默放行")
	}
	got, _ := os.ReadFile(path)
	if string(got) != bad {
		t.Errorf("迁移失败时原文件不得被改写，实际 %q", string(got))
	}
}

// TestMigrateConfigMissingFileOK appcore-12 对照：
// 文件不存在（IsNotExist）仍放行，这是唯一允许的静默路径。
func TestMigrateConfigMissingFileOK(t *testing.T) {
	app := New("", "", filepath.Join(t.TempDir(), "nope.yaml"))
	if err := app.migrateConfig(); err != nil {
		t.Errorf("文件不存在应放行，实际 err=%v", err)
	}
}

// TestStartupUpdateBranchAsyncViaHook appcore-15：
// 启动更新分支必须异步进入可替换入口 runCheckUpdateAndRestart。
// 与既有 TestStartupUpdateCheckIsAsyncWithTimeout（只覆盖 else 探测分支）互补：
// 本条把 EnableSelfUpdate+UpdateOnStartup 打开，断言替身在 2s 内被进入且入口不阻塞。
// 修复前：分支直接 go app.CheckUpdateAndRestart(false)，测试无法替身只能真打 GitHub。
func TestStartupUpdateBranchAsyncViaHook(t *testing.T) {
	restoreGlobalConfig(t)
	if err := os.Unsetenv("START_FROM_GUI"); err != nil {
		t.Fatalf("清理 START_FROM_GUI 失败: %v", err)
	}
	config.GlobalConfig = &config.Config{
		EnableSelfUpdate: true,
		UpdateOnStartup:  true,
		APIKey:           "k",
		SubscriptionKey:  "sub-key-long-enough-1234",
	}

	entered := make(chan bool, 1)
	release := make(chan struct{})
	checkUpdateAndRestartForTest = func(a *App, silent bool) {
		entered <- silent
		<-release
	}
	t.Cleanup(func() {
		checkUpdateAndRestartForTest = nil
		close(release)
	})

	app := &App{configPath: filepath.Join(t.TempDir(), "config.yaml")}
	start := time.Now()
	app.runStartupUpdateCheck()
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("启动更新分支必须立刻返回（纯异步），入口耗时 %v", elapsed)
	}
	select {
	case silent := <-entered:
		if silent {
			t.Error("启动路径 silentUpdate 应为 false")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("替身未被进入：启动更新分支没有走可替换入口")
	}
}

// TestUpdaterLiteralNRemoved appcore-11 附带：
// updater.go 第 136 行不再有字面量 `n（反引号+n），须为真换行 \n。
func TestUpdaterLiteralNRemoved(t *testing.T) {
	raw, err := os.ReadFile("updater.go")
	if err != nil {
		t.Fatalf("读 updater.go: %v", err)
	}
	if strings.Contains(string(raw), "`n") {
		t.Error("updater.go 仍含字面量 `n，应为真换行")
	}
}
