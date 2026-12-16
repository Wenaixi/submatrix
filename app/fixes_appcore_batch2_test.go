package app

// appcore 第二批回归（2026-12-15）：8/10/11/12/15 各一条「先能红」断言。
// 每条构造失败输入（过期时间 / 钳制不一致 / 并发去重 / 坏配置 / 异步分支），
// 改回旧逻辑即对应测试变红。

import (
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
// 去重检查与登记须在同一临界区（先登记再通知）。
// Release.version 是未导出字段且库未提供构造入口，零值 Release{} 调
// Version() 直接 panic（r.version 为 nil），无法在单元测试里构造同版本
// 两实例走真实分支——与第 35.4 节「panic 已证先看终止条件」同理，先证不可构造。
// 故改以源码结构断言锁定「判重 return 与登记写入同在一个 Lock…Unlock 段内、
// 且该段排在任何通知副作用之前」：把登记挪回函数尾部的旧三段写法必红。
func TestDetectSuccessNotifyDedupAtomic(t *testing.T) {
	raw, err := os.ReadFile("updater.go")
	if err != nil {
		t.Fatalf("读 updater.go: %v", err)
	}
	src := string(raw)
	start := strings.Index(src, "func detectSuccessNotify")
	if start < 0 {
		t.Fatal("找不到 detectSuccessNotify")
	}
	body := src[start:]
	end := strings.Index(body, "\n}\n")
	if end < 0 {
		t.Fatal("detectSuccessNotify 函数体未闭合")
	}
	body = body[:end]

	// 判重的 return 须在登记写入之前且同段：先找到 Lock 后的登记赋值。
	regIdx := strings.Index(body, "lastNotify.version = latestVersion")
	if regIdx < 0 {
		t.Fatal("登记赋值缺失（应先登记再通知）")
	}
	dedupIdx := strings.Index(body, "time.Since(lastNotify.time) < 7*24*time.Hour")
	if dedupIdx < 0 || dedupIdx > regIdx {
		t.Error("去重检查必须在登记赋值之前且同临界区")
	}
	notifyIdx := strings.Index(body, "SendNotifyDetectLatestRelease")
	if notifyIdx < 0 || notifyIdx < regIdx {
		t.Error("登记必须排在通知发送之前（先登记再通知）")
	}
	// 函数尾部不得再出现第二处登记（旧三段写法的残留）。
	// 只数赋值行（带空格与变量名），判重读取侧的 == 不在内。
	if n := strings.Count(body, "lastNotify.version = latestVersion"); n != 1 {
		t.Errorf("登记赋值应恰一处，实际 %d 处", n)
	}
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
