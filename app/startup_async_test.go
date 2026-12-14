package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/config"
	"github.com/creativeprojects/go-selfupdate"
)

// TestStartupUpdateCheckIsAsyncWithTimeout 行为级锁定启动探测不阻塞（AC-04）：
// 把探测替身换成「挂起直到被放行或 ctx 取消」的慢端点，调用
// runStartupUpdateCheck 后断言立刻返回（< 阈值），且替身确实收到了
// 带 deadline 的 ctx（30s 上限来自 startupUpdateProbeTimeout）。
// 若把 runStartupUpdateCheck 改回同步等待（子 goroutine 跑完再 <-done），
// 本条必然超时变红——慢替身不放行，入口就回不来。
func TestStartupUpdateCheckIsAsyncWithTimeout(t *testing.T) {
	restoreGlobalConfig(t)
	if err := os.Unsetenv("START_FROM_GUI"); err != nil {
		t.Fatalf("清理 START_FROM_GUI 失败: %v", err)
	}
	// 走 else 分支（仅探测不更新）：关掉自更新或不要求启动更新。
	config.GlobalConfig = &config.Config{EnableSelfUpdate: false, UpdateOnStartup: false}

	release := make(chan struct{})
	entered := make(chan context.Context, 1)
	startupProbeForTest = func(ctx context.Context) (*selfupdate.Release, bool, error) {
		entered <- ctx
		select {
		case <-release:
			return nil, false, nil
		case <-ctx.Done():
			return nil, false, ctx.Err()
		}
	}
	t.Cleanup(func() { startupProbeForTest = nil })

	app := &App{configPath: filepath.Join(t.TempDir(), "config.yaml")}
	start := time.Now()
	app.runStartupUpdateCheck()
	elapsed := time.Since(start)
	if elapsed > 2*time.Second {
		t.Fatalf("启动探测必须立刻返回（纯异步），慢替身挂起时入口耗时 %v", elapsed)
	}

	// 替身必须真的被启动（异步 goroutine 已进入探测），且 ctx 有 deadline。
	var probeCtx context.Context
	select {
	case probeCtx = <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("慢替身未被启动：探测 goroutine 没有进入探测")
	}
	deadline, ok := probeCtx.Deadline()
	if !ok {
		t.Fatal("探测 ctx 必须有 deadline（30s 上限），当前无界")
	}
	if d := time.Until(deadline); d <= 0 || d > startupUpdateProbeTimeout+time.Second {
		t.Errorf("探测 ctx deadline 应在 30s 上限内，剩余 %v", d)
	}
	close(release)
}
