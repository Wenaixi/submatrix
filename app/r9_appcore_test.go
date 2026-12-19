package app

// 第 9 轮回归：r8appcore-1..7。每条先能红，替身只替外部信号，不替换被测本体。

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

func mustMtime(t *testing.T, path string) time.Time {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi.ModTime()
}

// r8appcore-4 成功出口须推进 lastConfigMod（否则轮询会重复重载同一变更）。
func TestR9ApplyConfigAfterSaveAdvancesLastMod(t *testing.T) {
	restoreGlobalConfig(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("api-key: k\nlisten-port: \"8199\"\ncheck-interval: 2880\nsubscription-key: sub-1234567890abcd\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	app := New("", "", path)
	if err := app.InitConfigLoad(); err != nil {
		t.Fatal(err)
	}
	app.timerMu.Lock()
	app.interval = 2880
	app.timerMu.Unlock()
	app.configModMu.Lock()
	app.lastConfigMod = time.Time{}
	app.configModMu.Unlock()

	pending, err := app.ApplyConfigAfterSave()
	if err != nil {
		t.Fatal(err)
	}
	if pending {
		t.Fatal("空闲保存不应 pending")
	}
	// perm 0600 子键被 ensureCredentials 忽略，但 lastConfigMod 必须前进。
	app.configModMu.Lock()
	got := app.lastConfigMod
	app.configModMu.Unlock()
	if !got.Equal(mustMtime(t, path)) {
		t.Errorf("成功后应按当前文件 mtime 推进：got %v want %v", got, mustMtime(t, path))
	}
}

// r8appcore-5 行为级：pending 已置位时，若重载期间配置文件又被写新（mtime 前进），
// 本次消费的 mtime 已非最新，pending 必须保持；下一轮无新写入才清。
// 用「缺 subscription-key → ensureCredentials 在重载中写回」制造第二次写盘，
// 不再用字符串断言函数体（注释里出现关键字同样能骗过那种断言）。
func TestR9ApplyPendingReloadKeepsNewerPending(t *testing.T) {
	restoreGlobalConfig(t)
	config.GlobalConfig = &config.Config{}
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	content := []byte("api-key: k\nlisten-port: \"8199\"\ncheck-interval: 2880\n")
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatal(err)
	}
	app := New("", "", path)
	if err := app.InitConfigLoad(); err != nil {
		t.Fatal(err)
	}
	app.timerMu.Lock()
	app.interval = 2880
	app.timerMu.Unlock()

	// InitConfigLoad 的迁移可能已补写文件：重写成「缺订阅凭据」的原样，
	// 并把 mtime 压到过去，确保重载中的写回必然产生更新的 mtime。
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}

	app.pendingReload.Store(true)
	app.applyPendingReload()
	if !app.pendingReload.Load() {
		t.Fatal("重载期间 mtime 已前进，pending 不得被清（更新的变更会永久丢失）")
	}

	// 第二轮：ensureCredentials 已无写入，成功消费最新 mtime 后才允许清。
	app.applyPendingReload()
	if app.pendingReload.Load() {
		t.Fatal("mtime 已稳定时 applyPendingReload 应清掉 pending")
	}
}

// r8appcore-1 UpdateSubs ctx 须在循环后、调用前新建，且调用实参就是同一个 ctx：
// AST 断言实参 Ident 与 NewUpdateSubsContext 的接收变量同名（字符串顺序可被注释/重命名骗过）。
func TestR9UpdateSubsCtxCreatedAfterLoop(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "app.go", nil, 0)
	if err != nil {
		t.Fatalf("解析 app.go: %v", err)
	}
	var (
		ctxName  string
		ctxPos   token.Pos
		callArg  string
		callPos  token.Pos
		loopPos  token.Pos
		canceled bool
	)
	ast.Inspect(f, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.RangeStmt:
			if loopPos == token.NoPos && r9ExprString(x.X) == "groups" {
				loopPos = x.Pos()
			}
		case *ast.AssignStmt:
			if len(x.Rhs) != 1 {
				return true
			}
			ce, ok := x.Rhs[0].(*ast.CallExpr)
			if !ok || r9ExprString(ce.Fun) != "utils.NewUpdateSubsContext" {
				return true
			}
			ctxPos = x.Pos()
			if id, ok := x.Lhs[0].(*ast.Ident); ok {
				ctxName = id.Name
			}
		case *ast.CallExpr:
			switch r9ExprString(x.Fun) {
			case "utils.UpdateSubsWithContext":
				if len(x.Args) == 1 {
					callPos = x.Pos()
					callArg = r9ExprString(x.Args[0])
				}
			case "cancelUpdateSubs":
				canceled = true
			}
		}
		return true
	})
	if ctxName == "" || ctxPos == token.NoPos {
		t.Fatal("找不到 updateSubsCtx 的创建（utils.NewUpdateSubsContext）")
	}
	if callArg != ctxName {
		t.Fatalf("UpdateSubsWithContext 实参应为 %q，实际 %q（不是同一个 ctx）", ctxName, callArg)
	}
	if loopPos != token.NoPos && ctxPos < loopPos {
		t.Error("NewUpdateSubsContext 必须在组循环之后创建（总预算从调用起算）")
	}
	if callPos < ctxPos {
		t.Error("UpdateSubsWithContext 必须在 ctx 创建之后调用")
	}
	if !canceled {
		t.Error("调用后必须 cancelUpdateSubs() 释放预算定时器")
	}
}

// r8appcore-3 GeoDB 回调须 TryLock 且下载在锁外。
// 用 AST 而不是字符串：注释里写 TryLock 不算数，必须是 if 条件里的真实调用。
func TestR9GeoDBTryLockOutsideLock(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "cron.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var fn *ast.FuncDecl
	for _, d := range f.Decls {
		if fd, ok := d.(*ast.FuncDecl); ok && fd.Name.Name == "UpdateGeoDBCron" {
			fn = fd
		}
	}
	if fn == nil {
		t.Fatal("找不到 UpdateGeoDBCron")
	}

	// 只审 uc.AddFunc 的回调闭包，避免命中函数里 id 读写的 Lock/Unlock。
	var cb *ast.FuncLit
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		ce, ok := n.(*ast.CallExpr)
		if !ok || r9ExprString(ce.Fun) != "uc.AddFunc" {
			return true
		}
		for _, a := range ce.Args {
			if lit, ok := a.(*ast.FuncLit); ok {
				cb = lit
			}
		}
		return true
	})
	if cb == nil {
		t.Fatal("找不到 uc.AddFunc 回调闭包")
	}

	// TryLock 必须是 if 条件里的真实 CallExpr（形如 if !app.updateMu.TryLock()）。
	var tryIf *ast.IfStmt
	ast.Inspect(cb.Body, func(n ast.Node) bool {
		if tryIf != nil {
			return false
		}
		iff, ok := n.(*ast.IfStmt)
		if !ok || iff.Cond == nil {
			return true
		}
		ue, ok := iff.Cond.(*ast.UnaryExpr)
		if !ok || ue.Op != token.NOT {
			return true
		}
		ce, ok := ue.X.(*ast.CallExpr)
		if !ok || r9ExprString(ce.Fun) != "app.updateMu.TryLock" {
			return true
		}
		tryIf = iff
		return false
	})
	if tryIf == nil {
		t.Fatal("GeoDB 回调必须以 if !app.updateMu.TryLock() 作真实守卫（不得阻塞持 Lock）")
	}
	// 抢不到锁必须跳过本轮。
	hasReturn := false
	ast.Inspect(tryIf.Body, func(n ast.Node) bool {
		if _, ok := n.(*ast.ReturnStmt); ok {
			hasReturn = true
		}
		return true
	})
	if !hasReturn {
		t.Fatal("TryLock 失败分支必须 return 跳过本轮")
	}

	// 下载必须在 Unlock 之后：比较 AST 位置，锁只护状态切换。
	var unlockPos, dlPos token.Pos
	ast.Inspect(cb.Body, func(n ast.Node) bool {
		ce, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		switch r9ExprString(ce.Fun) {
		case "app.updateMu.Unlock":
			if unlockPos == token.NoPos {
				unlockPos = ce.Pos()
			}
		case "assets.UpdateGeoLite2DB":
			dlPos = ce.Pos()
		}
		return true
	})
	if unlockPos == token.NoPos || dlPos == token.NoPos || dlPos < unlockPos {
		t.Error("下载不得在锁内执行（锁只护状态切换，须 Unlock 后再下载）")
	}
}

// r8appcore-6 单策略超时分支限时等待 errCh 排空，须等 goroutine 真退出。
//
// 局限说明：tryUpdateOnce 内部自建 GitHub 客户端/Updater 并调用真实
// UpdateTo，没有可在包内替换的接缝，无法直接构造「下载 goroutine 超时
// 不退出」的行为用例；「aborted 后不再进下一策略」的行为已由
// TestR2UpdateStrategiesAbortOnWrappedAborted 用假策略覆盖。本测用
// go/parser AST 锁定接线：drainErrCh 为返回 bool 的闭包且真等待
// errCh/done/超时，ctx.Done 分支调用它并以返回值做条件判断，且该分支
// 内不得存在早于排空调用的 return（旧的超时直接 return ctx.Err() 必红）。
func TestR9TryUpdateOnceDrainsErrCh(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "updater.go", nil, 0)
	if err != nil {
		t.Fatalf("解析 updater.go: %v", err)
	}
	var fn *ast.FuncDecl
	for _, d := range f.Decls {
		if fd, ok := d.(*ast.FuncDecl); ok && fd.Name.Name == "tryUpdateOnce" {
			fn = fd
		}
	}
	if fn == nil {
		t.Fatal("找不到 tryUpdateOnce")
	}

	// drainErrCh 定义：返回 bool 的闭包，内部等待 errCh / done / 超时三路。
	var drainLit *ast.FuncLit
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		as, ok := n.(*ast.AssignStmt)
		if !ok || len(as.Lhs) != 1 || len(as.Rhs) != 1 {
			return true
		}
		if id, ok := as.Lhs[0].(*ast.Ident); !ok || id.Name != "drainErrCh" {
			return true
		}
		lit, ok := as.Rhs[0].(*ast.FuncLit)
		if ok {
			drainLit = lit
		}
		return true
	})
	if drainLit == nil {
		t.Fatal("找不到 drainErrCh 闭包定义（限时排空接线缺失）")
	}
	if drainLit.Type.Results == nil || len(drainLit.Type.Results.List) != 1 ||
		r9ExprString(drainLit.Type.Results.List[0].Type) != "bool" {
		t.Fatal("drainErrCh 必须返回 bool，供调用方判断 goroutine 是否真退出")
	}
	var recvErr, recvDone, timeoutCase bool
	ast.Inspect(drainLit.Body, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.UnaryExpr:
			if x.Op == token.ARROW {
				switch r9ExprString(x.X) {
				case "errCh":
					recvErr = true
				case "done":
					recvDone = true
				}
			}
		case *ast.CallExpr:
			if r9ExprString(x.Fun) == "time.After" {
				timeoutCase = true
			}
		}
		return true
	})
	if !recvErr || !recvDone || !timeoutCase {
		t.Fatalf("drainErrCh 必须限时等待 errCh/done：errCh=%v done=%v timeout=%v", recvErr, recvDone, timeoutCase)
	}

	// 定位 ctx.Done 超时分支（select 的分支是 CommClause）。
	var ctxCase *ast.CommClause
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if ctxCase != nil {
			return false
		}
		sel, ok := n.(*ast.SelectStmt)
		if !ok {
			return true
		}
		for _, st := range sel.Body.List {
			cc, ok := st.(*ast.CommClause)
			if !ok || cc.Comm == nil {
				continue
			}
			es, ok := cc.Comm.(*ast.ExprStmt)
			if !ok {
				continue
			}
			ue, ok := es.X.(*ast.UnaryExpr)
			if !ok || ue.Op != token.ARROW {
				continue
			}
			if ce, ok := ue.X.(*ast.CallExpr); ok && r9ExprString(ce.Fun) == "ctx.Done" {
				ctxCase = cc
				return false
			}
		}
		return true
	})
	if ctxCase == nil {
		t.Fatal("tryUpdateOnce 内找不到 ctx.Done 分支")
	}

	// ctx.Done 分支必须出现 if !drainErrCh() { return ... }：真调用且检查返回值。
	var drainCallPos token.Pos
	drainChecked := false
	abortedReturns := false
	for _, st := range ctxCase.Body {
		ast.Inspect(st, func(n ast.Node) bool {
			iff, ok := n.(*ast.IfStmt)
			if !ok {
				return true
			}
			ue, ok := iff.Cond.(*ast.UnaryExpr)
			if !ok || ue.Op != token.NOT {
				return true
			}
			ce, ok := ue.X.(*ast.CallExpr)
			if !ok || r9ExprString(ce.Fun) != "drainErrCh" {
				return true
			}
			drainChecked = true
			drainCallPos = ce.Pos()
			ast.Inspect(iff.Body, func(nn ast.Node) bool {
				if _, ok := nn.(*ast.ReturnStmt); ok {
					abortedReturns = true
				}
				return true
			})
			return true
		})
	}
	if !drainChecked {
		t.Fatal("ctx.Done 分支必须调用 drainErrCh() 并以返回值做条件判断")
	}
	if !abortedReturns {
		t.Fatal("drainErrCh() 返回 false 时必须有中止返回分支")
	}

	// 该分支不得有早于排空调用的 return（旧写法超时直接 return ctx.Err() 必红）。
	earlyReturn, lateReturn := false, false
	for _, st := range ctxCase.Body {
		ast.Inspect(st, func(n ast.Node) bool {
			if _, ok := n.(*ast.FuncLit); ok {
				return false
			}
			if rs, ok := n.(*ast.ReturnStmt); ok {
				if rs.Pos() < drainCallPos {
					earlyReturn = true
				} else {
					lateReturn = true
				}
			}
			return true
		})
	}
	if earlyReturn {
		t.Fatal("ctx.Done 分支存在早于 drainErrCh() 的 return（先排空再返回）")
	}
	if !lateReturn {
		t.Fatal("ctx.Done 分支缺少返回语句")
	}
}

func r9ExprString(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.Ident:
		return x.Name
	case *ast.SelectorExpr:
		return r9ExprString(x.X) + "." + x.Sel.Name
	case *ast.ParenExpr:
		return r9ExprString(x.X)
	case *ast.StarExpr:
		return "*" + r9ExprString(x.X)
	}
	return ""
}

// r8appcore-7 CheckEndTime 原子快照 + sub_info 一次取快照三处共用。
func TestR9CheckEndTimeSnapshotShared(t *testing.T) {
	restoreGlobalConfig(t)
	old := check.GetCheckEndTime()
	t.Cleanup(func() { check.SetCheckEndTime(old) })
	want := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	check.SetCheckEndTime(want)
	if got := check.GetCheckEndTime(); !got.Equal(want) {
		t.Fatalf("原子存取：got %v want %v", got, want)
	}
	raw, err := os.ReadFile("sub_info.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)
	i := strings.Index(src, "func buildSubscriptionInfo()")
	body := ""
	if i >= 0 {
		body = src[i:]
		if j := strings.Index(body, "\nfunc "); j >= 0 {
			body = body[:j]
		}
	}
	if strings.Contains(body, "check.CheckEndTime") {
		t.Error("sub_info 须一次取快照供三处共用，不得三处裸读全局")
	}
	if n := strings.Count(body, "GetCheckEndTime()"); n < 1 {
		t.Error("buildSubscriptionInfo 须取一次快照复用")
	}
	// calcNextResetTime 同理须走快照。
	if strings.Contains(src, "check.CheckEndTime") {
		t.Error("sub_info.go 不得残留裸读 check.CheckEndTime")
	}
	_ = config.GlobalConfig
}
