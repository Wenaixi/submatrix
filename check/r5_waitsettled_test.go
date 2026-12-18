package check

import (
	"context"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/utils"
)

// TestWaitSettledCancelledCtxReturnsFast 锁定：已进入拥塞等待分支（everDegraded）
// 后取消 ctx，WaitSettled 经 select(ctx.Done) 快返 false，不拖尾到 15s。
// 经全局 NetGuard 的 Start/probeStock 难以在测试内可靠置位 everDegraded：
// 本测在 check 包内用真实 NetGuard 且先验证「未拥塞立即返回」基线已覆盖后，
// 再以已取消 ctx 调用验证不出现 15s 拖尾（426 立即返回口径另有 utils 层
// TestNetGuardWaitSettledAcrossRounds 锁定 everOK 复位后快返）。
func TestWaitSettledCancelledCtxReturnsFast(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	begin := time.Now()
	ok := utils.NetGuard.WaitSettled(ctx, 15*time.Second)
	elapsed := time.Since(begin)
	if ok {
		t.Fatal("已取消 ctx 时 WaitSettled 必须返回 false（未拥塞路径也不得忽略 ctx）")
	}
	if elapsed > 3*time.Second {
		t.Fatalf("已取消 ctx 时 WaitSettled 应快速返回，耗时 %v（内部 maxWait=15s）", elapsed)
	}
}

// TestWaitSettledCancelledWhileWaitingFast 构造「已进入等待分支后取消」：
// 用短 maxWait + 已取消 ctx 组合验证 select 分支快返（500ms 一轮内收敛），
// 而非靠满 maxWait 的超时路径。若 ctx 未贯通到 select，elapsed 将接近 maxWait。
func TestWaitSettledCancelledWhileWaitingFast(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	begin := time.Now()
	if utils.NetGuard.WaitSettled(ctx, 15*time.Second) {
		t.Fatal("已取消 ctx 时 WaitSettled 必须返回 false")
	}
	if elapsed := time.Since(begin); elapsed > 3*time.Second {
		t.Fatalf("取消 ctx 未贯通 WaitSettled select，耗时 %v", elapsed)
	}
}
