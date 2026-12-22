package check

import (
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/config"
)

// TestETAGroupZeroLimitMeansUnlimited 锁定 CC-10：
// 组级显式 success-limit: 0 是「不限制」，不得回退到全局 success-limit。
func TestETAGroupZeroLimitMeansUnlimited(t *testing.T) {
	mustConfigForTest(t)
	oldLimit := config.Current().SuccessLimit
	defer func() {
		config.Mutate(func(c *config.Config) { c.SuccessLimit = oldLimit })
		ResetETA()
		SetHistoricalRate(0)
	}()
	config.Mutate(func(c *config.Config) { c.SuccessLimit = 100 })
	ResetETA()
	SetETATotalJobs(1000, 0) // 组显式 0：不限制
	SetHistoricalRate(10)
	Progress.Store(50)
	Available.Store(100) // 已达到全局值 100
	CheckStartTime = time.Now().Add(-10 * time.Second)
	UpdateETA()
	if got := ETASeconds.Load(); got <= 0 || got > 300 {
		t.Fatalf("组级 0 表示不限制，ETA 应按剩余节点继续计算，实得 %d", got)
	}
}

// TestETANoJumpOnStageSwitch 锁定 CC-07：
// 阶段切换后 Progress 换成新阶段的小基数，速率窗口必须一起清零，
// 且不得再用整轮平均兜底，否则 ETA 瞬间跳到荒谬值。
func TestETANoJumpOnStageSwitch(t *testing.T) {
	mustConfigForTest(t)
	oldMode := config.Current().ProgressMode
	prevSpeed := speedON
	speedON = true
	defer func() {
		config.Mutate(func(c *config.Config) { c.ProgressMode = oldMode })
		speedON = prevSpeed
		ResetETA()
		SetHistoricalRate(0)
	}()
	config.Mutate(func(c *config.Config) { c.ProgressMode = "stage" })
	ResetETA()
	SetETATotalJobs(100, 0)
	SetHistoricalRate(0)
	// 旧阶段已积累样本，随后阶段切换把 Progress 换成新阶段的小数字。
	rateHistMu.Lock()
	rateHist = []ratePoint{
		{t: time.Now().Add(-30 * time.Second), n: 100},
		{t: time.Now().Add(-10 * time.Second), n: 100},
	}
	rateHistMu.Unlock()
	CheckStartTime = time.Now().Add(-10 * time.Minute)
	pt := NewProgressTracker(100)
	pt.aliveSuccessTotal.Store(10)
	pt.FinishAliveStage() // 切到测速阶段，Progress 归零
	Progress.Store(5)     // 之后又完成 5 个测速任务
	UpdateETA()
	if got := ETASeconds.Load(); got > 120 {
		t.Fatalf("阶段切换后 ETA 不应因整轮平均兜底跳到荒谬值，实得 %d", got)
	}
}
