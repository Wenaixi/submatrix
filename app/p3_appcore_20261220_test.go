package app

// P3 批次回归（2026-12-20，app-core 区域）：每条都构造修复前必然失败的输入。
// 并发类用例不引用新加的锁字段，而是用真实的阻塞窗口构造确定性交错。

import (
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/config"
	"github.com/robfig/cron/v3"
)

// TestSetTimerAtomicTakeStopRebuildPublish 固化 app-core-2：
// setTimer 的「取出-停止-重建-发布」必须是原子段。
//
// 构造：旧 cron 的 job 阻塞在 release 上，A 调 setTimer 时会卡在等待 job 退出；
// 此时 B 再调 setTimer。修复前 B 会直接走完并发布新的 ticker（A 之后又覆盖它，
// B 的定时 goroutine 成为孤儿）；修复后 B 必须被挡在整段之外。
func TestSetTimerAtomicTakeStopRebuildPublish(t *testing.T) {
	restoreConfigForTest(t)
	cfg := *config.OriginDefaultConfig
	cfg.CronExpression = ""
	config.Store(&cfg)

	app := &App{done: make(chan struct{}), interval: 60}
	t.Cleanup(func() {
		app.shuttingDown.Store(true)
		app.stopTimerLocked()
		if c := app.takeCron(); c != nil {
			_ = c.Stop()
		}
	})

	// 造一个带「在跑 job」的旧 cron。
	oldCron := cron.New(cron.WithParser(cronParser))
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	if _, err := oldCron.AddFunc("* * * * * *", func() {
		select {
		case started <- struct{}{}:
		default:
		}
		<-release
	}); err != nil {
		t.Fatalf("注册旧 cron job: %v", err)
	}
	oldCron.Start()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("旧 cron job 未启动")
	}
	app.cron = oldCron

	aDone := make(chan struct{})
	go func() {
		app.setTimer()
		close(aDone)
	}()

	// 等 A 真的把旧 cron 取走（卡在 stopCronAndWait 里）。
	deadline := time.Now().Add(2 * time.Second)
	for {
		app.timerMu.Lock()
		taken := app.cron == nil
		app.timerMu.Unlock()
		if taken {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("A 未取走旧 cron")
		}
		time.Sleep(5 * time.Millisecond)
	}

	bDone := make(chan struct{})
	go func() {
		app.setTimer()
		close(bDone)
	}()

	// A 仍阻塞时，B 不得发布任何新定时器。
	time.Sleep(150 * time.Millisecond)
	app.timerMu.Lock()
	tickerPublished := app.ticker != nil
	app.timerMu.Unlock()
	if tickerPublished {
		t.Fatal("A 尚未完成时 B 已发布新 ticker：setTimer 整段未串行化，A 之后会覆盖并遗留孤儿定时器")
	}

	close(release)
	select {
	case <-aDone:
	case <-time.After(3 * time.Second):
		t.Fatal("A 未在 job 退出后完成")
	}
	select {
	case <-bDone:
	case <-time.After(3 * time.Second):
		t.Fatal("B 未在 A 释放后完成")
	}
}

// TestBackgroundLoopsExitOnStop 固化 app-core-8：
// Run 启动的两个常驻循环必须能以 stopCh 关闭退出。
// 修复前是 for range（ticker.C 不会因 Stop 关闭、checkChan 从不关闭），
// 两个 goroutine 永久阻塞，wait 永不返回。
func TestBackgroundLoopsExitOnStop(t *testing.T) {
	stopCh := make(chan struct{})
	app := &App{
		stopCh:    stopCh,
		checkChan: make(chan struct{}),
	}
	wait := app.startBackgroundLoops()
	close(stopCh)

	done := make(chan struct{})
	go func() {
		wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("stopCh 关闭后后台循环仍未退出（goroutine 泄漏）")
	}
}

// TestStopReplacedCronSkipsWaitInsideJob 固化 app-core-9：
// 当前 goroutine 正处在该 cron 的 job 内时（applyPendingReload → setTimer），
// 停止旧 cron 不得等待 job 退出（等于等自己，只会耗满 5s）。
func TestStopReplacedCronSkipsWaitInsideJob(t *testing.T) {
	app := &App{}

	c := cron.New(cron.WithParser(cronParser))
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	if _, err := c.AddFunc("* * * * * *", func() {
		select {
		case started <- struct{}{}:
		default:
		}
		<-release
	}); err != nil {
		t.Fatalf("注册 cron job: %v", err)
	}
	c.Start()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("cron job 未启动")
	}

	app.cronJobDepth.Add(1) // 模拟当前 goroutine 正处在该 cron 的 job 内
	begin := time.Now()
	app.stopReplacedCron(c)
	elapsed := time.Since(begin)
	if elapsed > time.Second {
		t.Fatalf("job 内停止旧 cron 不得等待自身退出，实际耗时 %v（5s 超时）", elapsed)
	}

	app.cronJobDepth.Add(-1)
	close(release)
}

// TestSetTimerReportsCronActive 固化 app-core-10：
// setTimer 必须报告是否真正启用了 cron。表达式写错时它已退回间隔模式，
// 若仍让 Run 以为「有 cron」就会跳过启动首检，首轮最长延迟一个间隔（48h）。
func TestSetTimerReportsCronActive(t *testing.T) {
	restoreConfigForTest(t)
	cfg := *config.OriginDefaultConfig
	config.Store(&cfg)

	app := &App{done: make(chan struct{}), interval: 60}
	t.Cleanup(func() {
		app.shuttingDown.Store(true)
		app.stopTimerLocked()
		if c := app.takeCron(); c != nil {
			_ = c.Stop()
		}
	})

	config.Mutate(func(c *config.Config) { c.CronExpression = "这不是 cron 表达式" })
	if app.setTimer() {
		t.Error("表达式解析失败退回间隔模式时必须返回 false，Run 据此做启动首检")
	}

	config.Mutate(func(c *config.Config) { c.CronExpression = "0 2 * * *" })
	if !app.setTimer() {
		t.Error("合法 cron 启动成功应返回 true")
	}

	config.Mutate(func(c *config.Config) { c.CronExpression = "" })
	if app.setTimer() {
		t.Error("未配置表达式（间隔模式）必须返回 false")
	}
}
