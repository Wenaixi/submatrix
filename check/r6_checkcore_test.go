package check

import (
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// setupProgressStage 固定 stage 进度模式与阶段开关，测试结束还原全局状态。
func setupProgressStage(t *testing.T, speed, media bool) {
	t.Helper()
	if config.Current() == nil {
		config.Store(&config.Config{})
	}
	oldMode := config.Current().ProgressMode
	config.Mutate(func(c *config.Config) { c.ProgressMode = "stage" })
	prevSpeed, prevMedia := speedON, mediaON
	speedON, mediaON = speed, media
	t.Cleanup(func() {
		config.Mutate(func(c *config.Config) { c.ProgressMode = oldMode })
		speedON, mediaON = prevSpeed, prevMedia
	})
}

// R6-1：测速阶段的 slow/达限回滚不得把测活阶段重新判成「无活节点」。
// 旧实现 FinishAliveStage 读可回滚的 aliveSuccess，回滚到 0 即 Finalize，
// 阶段停在「测活」、测速进度不再刷新。
func TestR6FinishAliveStageImmuneToAliveRollback(t *testing.T) {
	setupProgressStage(t, true, false)

	pt := NewProgressTracker(4)
	pt.CountAlive(true)       // 一个活节点交棒
	pt.RollbackAliveSuccess() // 测速并发中 slow/达限回滚把 aliveSuccess 清零
	if got := pt.aliveSuccess.Load(); got != 0 {
		t.Fatalf("前置条件：aliveSuccess 应被回滚到 0，实得 %d", got)
	}

	pt.FinishAliveStage()

	if got := pt.currentStage.Load(); got != 1 {
		t.Fatalf("回滚后应进入测速阶段 stage=1，实得 %d（提前 Finalize 即本回归）", got)
	}
	if pt.finalized.Load() {
		t.Fatal("已有节点交棒时 FinishAliveStage 不得提前 Finalize")
	}
}

// R6-2：没有活节点时仍走早停：FinishAliveStage 直接 Finalize，不空转测速阶段。
func TestR6FinishAliveStageFinalizesWithoutAlive(t *testing.T) {
	setupProgressStage(t, true, false)

	pt := NewProgressTracker(2)
	pt.FinishAliveStage()

	if !pt.finalized.Load() {
		t.Fatal("零活节点时 FinishAliveStage 应 Finalize")
	}
	if got := pt.currentStage.Load(); got != 0 {
		t.Fatalf("零活节点不应进入测速阶段，stage 实得 %d", got)
	}

	// Finalize 是终态：进度必须与显示总数一致（满值），且后续 refresh 不得回退。
	// 旧实现 Finalize 写满后又调 refresh，refreshStage 不认 finalized，
	// 把 Progress 改回阶段内的 0（auto 模式经 refreshDynamic 转派同样受影响）。
	if got, want := Progress.Load(), ProxyCount.Load(); got != want {
		t.Fatalf("Finalize 后 Progress(%d) 应与 ProxyCount(%d) 一致", got, want)
	}
	if got := Progress.Load(); got != 2 {
		t.Fatalf("Finalize 应把进度写满为 2，实得 %d", got)
	}
	pt.refresh()
	if got, want := Progress.Load(), ProxyCount.Load(); got != want {
		t.Fatalf("Finalize 后 refresh 回退：Progress(%d) ProxyCount(%d)", got, want)
	}
	if got := Progress.Load(); got != 2 {
		t.Fatalf("Finalize 后 refresh 不应改变进度，实得 %d", got)
	}
}
