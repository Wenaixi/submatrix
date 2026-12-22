package check

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/config"
)

// check-core-2：ForceClose 监视器必须在派生上下文之后启动，且监视的是派生上下文。
// 旧实现先起 goroutine 按引用捕获 ctx/cancel，随后又对同一变量重新赋值，
// 属无同步读写的数据竞争（-race 可复现；本机无 gcc 跑不了 -race，交 CI）。
func TestStartForceCloseWatcherCancelsDerivedContext(t *testing.T) {
	ForceClose.Store(true)
	t.Cleanup(func() { ForceClose.Store(false) })

	parent, parentCancel := context.WithCancel(context.Background())
	defer parentCancel()

	ctx, cancel := startForceCloseWatcher(parent, parentCancel)
	defer cancel()

	select {
	case <-ctx.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("ForceClose 置位后监视器应取消派生上下文")
	}

	// 派生上下文必须携带父级取消函数（原 WithValue 语义不能丢）。
	if fn, _ := ctx.Value(cancelCtxKey{}).(context.CancelFunc); fn == nil {
		t.Fatal("派生上下文应携带父级取消函数")
	}
}

// check-core-5：启动日志里的 download-timeout 必须与测速本体一致取组级值。
// 旧实现打印全局 config.Current().DownloadTimeout，而 platform.CheckSpeed
// 实际用 pc.grp.DownloadTimeout；同一条日志里的 download-mb 却是组级值。
func TestSpeedStageArgsUsesGroupDownloadTimeout(t *testing.T) {
	args := speedStageArgs(config.ResolvedGroupConfig{
		MinSpeed:        123,
		DownloadTimeout: 30,
		DownloadMB:      7,
	})
	got := map[string]any{}
	for i := 0; i+1 < len(args); i += 2 {
		got[fmt.Sprint(args[i])] = args[i+1]
	}
	if got["download-timeout"] != 30 {
		t.Fatalf("download-timeout 应取组级 30，实得 %v", got["download-timeout"])
	}
	if got["download-mb"] != 7 {
		t.Fatalf("download-mb 应取组级 7，实得 %v", got["download-mb"])
	}
	if got["min-speed"] != 123 {
		t.Fatalf("min-speed 应取组级 123，实得 %v", got["min-speed"])
	}
}

// check-core-6：alive 阶段达限回收时，补计的阶段必须是节点本应进入的下一阶段。
func TestPendingAbandonStageFollowsNextStage(t *testing.T) {
	if got := pendingAbandonStage(true); got != abandonStageSpeed {
		t.Fatalf("speedON 时应补测速阶段，实得 %v", got)
	}
	if got := pendingAbandonStage(false); got != abandonStageMedia {
		t.Fatalf("未测速时应补媒体阶段，实得 %v", got)
	}
}

// 达限回收不得凭空增加 mediaDone（旧实现无条件按 media 补计）。
func TestAliveLimitAbandonCountsSpeedNotMedia(t *testing.T) {
	if config.Current() == nil {
		config.Store(&config.Config{})
	}
	pt := NewProgressTracker(1)
	pc := &ProxyChecker{pt: pt}
	job := &ProxyJob{}
	pc.abandonJob(job, "达到成功节点数量限制", pendingAbandonStage(true))
	if got := pt.mediaDone.Load(); got != 0 {
		t.Fatalf("speedON 达限不应增加 mediaDone，实得 %d", got)
	}
	if got := pt.speedDone.Load(); got != 1 {
		t.Fatalf("speedON 达限应补计一次测速进度，实得 %d", got)
	}
}
