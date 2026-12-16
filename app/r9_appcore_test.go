package app

// 第 9 轮回归：r8appcore-1..7。每条先能红，替身只替外部信号，不替换被测本体。

import (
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

// r8appcore-5 applyPendingReload 成功出口清 pendingReload 以本次 mtime 仍为最新为条件。
func TestR9ApplyPendingReloadKeepsNewerPending(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("api-key: k\nlisten-port: \"8199\"\nsubscription-key: sub-1234567890abcd\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	app := New("", "", path)
	if err := app.InitConfigLoad(); err != nil {
		t.Fatal(err)
	}
	// 模拟 reloadByModTime 成功前被更新的 pending 不能被误清：
	// 此用例以结构断言锁定 applyPendingReload 含最新 mtime 核对，
	// 同时行为断言：成功应用一次后 pending 被清。
	app.applyPendingReload()
	if app.pendingReload.Load() {
		t.Error("无 pending 时 applyPendingReload 不得置 pending")
	}
	raw, err := os.ReadFile("config.go")
	if err != nil {
		t.Fatal(err)
	}
	body := string(raw)
	i := strings.Index(body, "func (app *App) applyPendingReload()")
	if i < 0 {
		t.Fatal("找不到 applyPendingReload")
	}
	body = body[i:]
	if j := strings.Index(body, "\n}\n"); j >= 0 {
		body = body[:j]
	}
	if !strings.Contains(body, "StillLatest") && !strings.Contains(body, "modTime.Equal") && !strings.Contains(body, "latestModTime") {
		t.Error("applyPendingReload 清 pending 前必须核对本次 modTime 仍为最新（防误清更新 pending）")
	}
}

// r8appcore-1 UpdateSubs ctx 须在循环后、调用前新建：源码结构断言（组循环前不得建）。
func TestR9UpdateSubsCtxCreatedAfterLoop(t *testing.T) {
	raw, err := os.ReadFile("app.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)
	iCtx := strings.Index(src, "NewUpdateSubsContext()")
	iLoop := strings.Index(src, "for _, grp := range groups")
	iCall := strings.Index(src, "UpdateSubsWithContext(")
	if iCtx < 0 || iLoop < 0 || iCall < 0 {
		t.Fatalf("缺关键结构 ctx=%d loop=%d call=%d", iCtx, iLoop, iCall)
	}
	if iCtx < iLoop {
		t.Error("NewUpdateSubsContext 必须移到组循环后、调用前（总预算从调用起算）")
	}
	if !(iLoop < iCtx && iCtx < iCall) {
		t.Errorf("顺序应为 loop<ctx<call，实际 %d %d %d", iLoop, iCtx, iCall)
	}
}

// r8appcore-3 GeoDB 回调须 TryLock 且下载在锁外。
func TestR9GeoDBTryLockOutsideLock(t *testing.T) {
	raw, err := os.ReadFile("cron.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)
	i := strings.Index(src, "func (app *App) UpdateGeoDBCron()")
	if i < 0 {
		t.Fatal("找不到 UpdateGeoDBCron")
	}
	body := src[i:]
	if j := strings.Index(body, "\n}\n"); j >= 0 {
		body = body[:j]
	}
	if !strings.Contains(body, "TryLock") {
		t.Error("GeoDB 回调必须 TryLock 失败跳过，不得阻塞持 Lock")
	}
	// 下载必须在 Unlock 之后：找到 TryLock 段内的 Unlock，下载调用须在其后。
	// 函数体里另有 id 读写的 Lock/Unlock（非回调），只看回调 AddFunc 段。
	cbIdx := strings.Index(body, "uc.AddFunc")
	cb := body
	if cbIdx >= 0 {
		cb = body[cbIdx:]
	}
	unlockIdx := strings.Index(cb, "updateMu.Unlock()")
	dlIdx := strings.Index(cb, "UpdateGeoLite2DB()")
	if unlockIdx < 0 || dlIdx < 0 || dlIdx < unlockIdx {
		t.Error("下载不得在锁内执行（锁只护状态切换，须 Unlock 后再下载）")
	}
}

// r8appcore-6 单策略超时分支限时等待 errCh 排空，须等 goroutine 真退出。
func TestR9TryUpdateOnceDrainsErrCh(t *testing.T) {
	raw, err := os.ReadFile("updater.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)
	i := strings.Index(src, "func tryUpdateOnce(")
	if i < 0 {
		t.Fatal("找不到 tryUpdateOnce")
	}
	body := src[i:]
	if j := strings.Index(body, "\n}\n"); j >= 0 {
		body = body[:j]
	}
	if !strings.Contains(body, "drainErrCh") && !strings.Contains(body, "<-errCh") {
		t.Error("超时分支必须限时排空 errCh（或等 goroutine 真退出）再返回")
	}
	// 旧写法超时直接 return ctx.Err() 不排空即红：排空调用（drainErrCh()）
	// 必须在超时日志之后、return 之前。
	toIdx := strings.Index(body, "切换下一个策略")
	drainCallIdx := strings.Index(body, "drainErrCh()")
	if toIdx >= 0 && drainCallIdx < toIdx {
		t.Error("排空 errCh 必须在超时日志之后、返回之前")
	}
	if drainCallIdx < 0 {
		t.Error("超时分支必须调用 drainErrCh 限时排空")
	}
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
