package utils

import (
	"os"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// resetSignalState 复位退出路径的进程级状态，并接管「强退」与超时，
// 让「hook 阻塞」「5s 兜底」这些行为能在测试里观测而不真的结束测试进程。
func resetSignalState(t *testing.T) (exited chan int) {
	t.Helper()
	origTimeout := exitTimeout
	origExit := exitFunc
	origHook := ShutdownHook
	origBefore := BeforeExitHook

	exitTimeout = 50 * time.Millisecond
	exited = make(chan int, 4)
	exitFunc = func(code int) { exited <- code }
	ShutdownHook = nil
	BeforeExitHook = nil
	resetExitFlags()

	t.Cleanup(func() {
		exitTimeout = origTimeout
		exitFunc = origExit
		ShutdownHook = origHook
		BeforeExitHook = origBefore
		resetExitFlags()
	})
	return exited
}

// resetExitFlags 清空进程级一次性与「已武装」标记，让每个用例从干净状态开始。
func resetExitFlags() {
	ctrlCOccurred.Store(false)
	exitArmed.Store(false)
	shutdownOnce = sync.Once{}
	stopOnce = sync.Once{}
	exitTimerMu.Lock()
	if exitTimer != nil {
		exitTimer.Stop()
		exitTimer = nil
	}
	exitTimerMu.Unlock()
	ShutdownDoneHook = nil
}

// startInterruptHandler 启动中断处理器，并保证用例结束时它已退出。
//
// 为什么必须等它退出：测试通过 resetSignalState 的 Cleanup 恢复 exitFunc、
// ShutdownHook 等包级变量，handler goroutine 若仍在运行并读取它们，
// -race 会报数据竞争。close(sigs) 让 range 结束，done 确认已返回。
// Cleanup 后进先出，本函数的收尾先于 resetSignalState 的恢复执行。
func startInterruptHandler(t *testing.T, sigs chan os.Signal, stop chan struct{}, forceClose, checking *atomic.Bool) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		handleInterrupts(sigs, stop, forceClose, checking)
	}()
	t.Cleanup(func() {
		close(sigs)
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Error("中断处理器未在预期时间内退出")
		}
	})
}

func waitCond(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("等待超时: %s", what)
}

// 对应 glue-02：hook 同步执行时，close(stop) 与 5s 兜底定时器都排在它之后，
// hook 一阻塞，进程既不能优雅退出也不会强退。
func TestShutdownClosesStopAndArmsTimerBeforeBlockingHook(t *testing.T) {
	exited := resetSignalState(t)

	hookEntered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	ShutdownHook = func() {
		once.Do(func() { close(hookEntered) })
		<-release
	}
	defer close(release)

	sigs := make(chan os.Signal, 4)
	stop := make(chan struct{})
	var forceClose, checking atomic.Bool
	startInterruptHandler(t, sigs, stop, &forceClose, &checking)

	sigs <- syscall.SIGTERM

	select {
	case <-hookEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("ShutdownHook 未被调用")
	}
	select {
	case <-stop:
	case <-time.After(2 * time.Second):
		t.Fatal("hook 阻塞时 stop 未关闭：app.Run 永远等不到退出信号")
	}
	select {
	case <-exited:
	case <-time.After(2 * time.Second):
		t.Fatal("兜底强退定时器未武装：hook 阻塞时进程会永久卡住")
	}
}

// 对应 glue-01：SIGTERM 来自 docker stop / systemd，语义是「现在退出」，
// 不应该被「检测中」分支吞掉。
func TestSigtermExitsEvenWhileChecking(t *testing.T) {
	resetSignalState(t)

	sigs := make(chan os.Signal, 4)
	stop := make(chan struct{})
	var forceClose, checking atomic.Bool
	checking.Store(true)
	startInterruptHandler(t, sigs, stop, &forceClose, &checking)

	sigs <- syscall.SIGTERM

	select {
	case <-stop:
	case <-time.After(2 * time.Second):
		t.Fatal("检测中收到 SIGTERM 只置标志不退出：容器停机退化为 SIGKILL")
	}
	if !forceClose.Load() {
		t.Fatal("SIGTERM 应同时置强制关闭标志，让在跑的检测收尾")
	}
}

// Ctrl+C 的「第一次只停检测」语义必须保留：第一次不关 stop，第二次立即退出。
func TestSigintFirstStopsCheckSecondExits(t *testing.T) {
	resetSignalState(t)

	sigs := make(chan os.Signal, 4)
	stop := make(chan struct{})
	var forceClose, checking atomic.Bool
	checking.Store(true)
	startInterruptHandler(t, sigs, stop, &forceClose, &checking)

	sigs <- syscall.SIGINT
	waitCond(t, "第一次 Ctrl+C 应置强制关闭标志", forceClose.Load)
	time.Sleep(100 * time.Millisecond)
	select {
	case <-stop:
		t.Fatal("第一次 Ctrl+C 不应关闭 stop：应等本轮结果收集完")
	default:
	}

	sigs <- syscall.SIGINT
	select {
	case <-stop:
	case <-time.After(2 * time.Second):
		t.Fatal("第二次 Ctrl+C 应立即退出")
	}
}

// U2：Shutdown 正常完成时取消兜底——完成窗口内不再强退；
// 挂死（hook 不返回）时只等兜底窗口，不提前取消。
func TestCancelExitTimerAfterShutdownDone(t *testing.T) {
	exited := resetSignalState(t)

	done := make(chan struct{})
	ShutdownHook = func() { close(done) }
	ShutdownDoneHook = func() { CancelExitTimer() }

	sigs := make(chan os.Signal, 4)
	stop := make(chan struct{})
	var forceClose, checking atomic.Bool
	startInterruptHandler(t, sigs, stop, &forceClose, &checking)
	sigs <- syscall.SIGTERM

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("ShutdownHook 未被调用")
	}
	// 等高过 exitTimeout（50ms）：已取消则绝不触发强退。
	time.Sleep(200 * time.Millisecond)
	select {
	case code := <-exited:
		t.Fatalf("Shutdown 正常完成后兜底不应触发，实际 exit(%d)", code)
	default:
	}
}

// U2：CancelExitTimer 幂等——未武装直接调用不 panic。
func TestCancelExitTimerIdempotent(t *testing.T) {
	resetSignalState(t)
	CancelExitTimer()
	CancelExitTimer()
}

// D1：取消兜底后再收到信号必须能重新武装。
// 旧实现 exitArmed 只置不复位：Run 返回后（GUI 外壳仍存活）的
// SIGTERM/SIGINT 永远不再武装兜底，进程被静默卡住。
func TestCancelExitTimerRearmsNextSignal(t *testing.T) {
	exited := resetSignalState(t)
	exitTimeout = 500 * time.Millisecond

	sigs := make(chan os.Signal, 4)
	stop := make(chan struct{})
	var forceClose, checking atomic.Bool
	startInterruptHandler(t, sigs, stop, &forceClose, &checking)

	sigs <- syscall.SIGTERM
	waitCond(t, "首次信号应武装兜底定时器", func() bool {
		exitTimerMu.Lock()
		defer exitTimerMu.Unlock()
		return exitTimer != nil
	})
	// 模拟 Run 的全部 defer 清理完成：取消兜底。
	CancelExitTimer()

	// 已成功取消：不得到达 exitTimeout 就强退。
	select {
	case <-exited:
		t.Fatal("取消后的兜底定时器仍在窗口内触发")
	case <-time.After(700 * time.Millisecond):
	}

	// 第二次信号必须重新武装（旧实现此处永远等不到）。
	sigs <- syscall.SIGTERM
	select {
	case <-exited:
	case <-time.After(2 * time.Second):
		t.Fatal("取消后再收到信号未重新武装兜底：后续 SIGTERM/SIGINT 被静默吞掉")
	}
}

// 退出路径要幂等：多次中断只调一次 hook（hook 与 app.Run 会并发 shut down）。
func TestShutdownHookRunsAtMostOnce(t *testing.T) {
	resetSignalState(t)

	var calls atomic.Int32
	ShutdownHook = func() { calls.Add(1) }

	sigs := make(chan os.Signal, 4)
	stop := make(chan struct{})
	var forceClose, checking atomic.Bool
	startInterruptHandler(t, sigs, stop, &forceClose, &checking)

	sigs <- syscall.SIGTERM
	sigs <- syscall.SIGTERM
	sigs <- syscall.SIGINT

	waitCond(t, "ShutdownHook 应被调用一次", func() bool { return calls.Load() >= 1 })
	time.Sleep(100 * time.Millisecond)
	if got := calls.Load(); got != 1 {
		t.Fatalf("ShutdownHook 应只调用一次，实际 %d 次", got)
	}
}

// R7：8 秒兜底强退必须使用非零退出码。
// 走到兜底说明优雅退出未在预算内完成，写 0 会让 docker/systemd 的
// restart=on-failure 把它当成正常结束而不重启，卡死的服务永远停着。
func TestShutdownFallbackExitCodeNonZero(t *testing.T) {
	exited := resetSignalState(t)

	stop := make(chan struct{})
	beginShutdown(stop)

	select {
	case code := <-exited:
		if code == 0 {
			t.Fatal("兜底强退不得使用退出码 0（会被 restart=on-failure 当作正常退出而不重启）")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("兜底强退定时器未触发")
	}
}
