package utils

import (
	"log/slog"
	"os"
	"os/signal"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

var ctrlCOccurred atomic.Bool

// 退出路径的三道一次性闸门。
//
// stopOnce：stop 只关一次（重复 close 会 panic）。
// exitArmed：8 秒兜底定时器只武装一次，且必须**先于** ShutdownHook 武装 ——
// 历史实现的顺序是「同步 hook → close(stop) → AfterFunc」，hook 一阻塞，
// 保险对最需要它的那段代码零保护，进程既不能优雅退出也不会强退。
// shutdownOnce：hook 只启动一次。信号到达后 hook 与 app.Run 会并发收尾，
// 重复 Shutdown 会二次关闭 server / watcher / 分享统计。
var (
	stopOnce     sync.Once
	exitArmed    atomic.Bool
	shutdownOnce sync.Once
)

// exitTimeout 是「收到退出信号后最多再等多久」。声明为变量只为让测试缩短它。
// app 的 5s 总预算自 shutdownOnceBody 入口起算，覆盖分享统计 Flush、cron
// 等待、checking 等待、watcher.Close（goroutine+select 限时）与 HTTP 关闭，
// 外加 500ms 收尾；正常路径最坏约 5.5s，落在 8s 兜底内。Flush 自身不可中断，
// 若其阻塞超过预算，兜底定时器会在 8s 时强退。兜底取消在 Run 全部 defer
// 清理完成之后（R2-4），窗口自信号到达起算，成功/失败路径同一口径。
// 8 秒仍留在容器默认 10 秒宽限内；最坏总耗时仍由 8 秒兜底界住。
var exitTimeout = 8 * time.Second

// exitTimer 是已武装的兜底定时器句柄，可测试替换窗口内验证取消。
// exitTimerMu 护住它的赋值与取消：beginShutdown 在信号 goroutine 里
// 赋值，CancelExitTimer 在 Shutdown 完成 goroutine 里读，裸读写是
// 数据竞争（race detector 可检出）。
var (
	exitTimer   *time.Timer
	exitTimerMu sync.Mutex
)

// exitFunc 生产上就是 os.Exit；测试替换它来观测兜底是否真的被武装。
var exitFunc = os.Exit

// ResetCtrlCOnce 复位「本次检测已按过一次 Ctrl+C」的标记。
//
// 必须在每轮检测开始前调用。该标记是进程级布尔，若不复位，
// 第一次检测按过 Ctrl+C 之后它恒为 true，第二轮再按就会跳过
// 优雅停止分支直接 os.Exit —— 当轮尚未落盘的结果全部丢失。
func ResetCtrlCOnce() {
	ctrlCOccurred.Store(false)
}

// BeforeExitHook 在 os.Exit 前调用的清理函数
var (
	BeforeExitHook func()
	// ShutdownHook 由信号协程异步调用。hook 内不得 os.Exit：退出会跳过
	// 主循环（app.Run）的 defer 清理；只应做幂等 Shutdown，把清理交给主循环。
	ShutdownHook func()
	// ShutdownDoneHook 在 Shutdown 返回后调用。取消兜底定时器前必须确认
	// 所有清理都已完成，否则清理窗口会失去兜底。
	ShutdownDoneHook func()
)

func SetupSignalHandler(forceClose *atomic.Bool, checking *atomic.Bool) <-chan struct{} {
	slog.Debug("设置信号处理器")

	stop := make(chan struct{})

	// 缓冲 4 而不是 1：hook 改为异步后 goroutine 不会再停在 hook 上，
	// 但连按 Ctrl+C、或 k8s 连发 SIGTERM+SIGINT 时，仍要保证后续信号不被静默丢弃。
	ctrlCSigChan := make(chan os.Signal, 4)
	signal.Notify(ctrlCSigChan, syscall.SIGINT, syscall.SIGTERM)

	hubSigChan := make(chan os.Signal, 1)
	signal.Notify(hubSigChan, syscall.SIGHUP)

	go handleInterrupts(ctrlCSigChan, stop, forceClose, checking)

	go func() {
		for sig := range hubSigChan {
			slog.Info("收到 HUB 信号", "sig", sig)
			forceClose.Store(true)
			slog.Info("HUB 模式: 已设置强制关闭标志，任务将自动结束，程序继续运行")
		}
	}()

	return stop
}

// handleInterrupts 处理 SIGINT / SIGTERM。
//
// 单独拆出来是为了可测：向本进程投递 SIGINT 在 Windows 上做不到
// （os.Process.Signal 只支持 Kill），测试改用合成通道直接喂信号，
// 这样「SIGTERM 也必须退出」这类契约才能被断言。
func handleInterrupts(sigs <-chan os.Signal, stop chan struct{}, forceClose, checking *atomic.Bool) {
	for sig := range sigs {
		slog.Debug("收到中断信号", "sig", sig)

		if checking.Load() {
			forceClose.Store(true)
			// 「第一次只停检测、等结果收集」的语义只对 Ctrl+C（SIGINT）成立。
			// SIGTERM 来自 docker stop / systemd / k8s 驱逐，语义是「现在退出」；
			// 把它也吞掉会让编排方在宽限期后 SIGKILL，正在跑的那一轮连同未落盘的组结果一起丢。
			if sig == syscall.SIGINT && ctrlCOccurred.CompareAndSwap(false, true) {
				slog.Warn("已发送停止检测信号，正在等待结果收集。再次按 Ctrl+C 将进入关闭流程（放行主循环并武装强退兜底）")
				continue
			}
		}

		beginShutdown(stop)
	}
}

// beginShutdown 是退出路径的唯一入口，三步顺序不可调换：
//  1. 先 close(stop) 放行 app.Run —— 否则它永远卡在 <-stopCh；
//  2. 再武装 8 秒兜底，保证 hook 卡住时进程仍会退出（docker 默认宽限期 10 秒）；
//  3. 最后异步跑 hook，绝不占用信号 goroutine，否则后续信号进不来。
func beginShutdown(stop chan struct{}) {
	stopOnce.Do(func() { close(stop) })

	// 武装与取消必须互斥：CAS 与赋值若分处锁外，CancelExitTimer 可能
	// 恰好落在两者之间，复位 exitArmed 后又赋上一个仍在跑的定时器。
	exitTimerMu.Lock()
	if exitArmed.CompareAndSwap(false, true) {
		// 快照后再进回调：回调可能在很久之后才触发，届时关闭流程或测试
		// 已恢复这些包级变量，直接读全局会构成数据竞争（-race 实测）。
		beforeExit := BeforeExitHook
		exitFn := exitFunc
		exitTimer = time.AfterFunc(exitTimeout, func() {
			if beforeExit != nil {
				beforeExit() // 调用 app 注册的清理逻辑
			}
			// 兜底强退用非零码：走到这里说明优雅退出没能在预算内完成，
			// 进程是被迫结束而不是正常结束。写 0 会让 docker/systemd 的
			// restart=on-failure 把它当成成功退出而不重启，卡死的服务
			// 永远停在停机状态。代价是配了 restart=on-failure 时会重启一次
			//（这正是兜底的目的）；正常退出路径不经过这里，退出码不受影响。
			exitFn(1)
		})
	}
	exitTimerMu.Unlock()

	shutdownOnce.Do(func() {
		// 同理快照：hook goroutine 与用例清理并发时不得读包级变量。
		hook := ShutdownHook
		doneHook := ShutdownDoneHook
		if hook == nil {
			return
		}
		go func() {
			hook()
			if doneHook != nil {
				doneHook()
			}
		}()
	})
}

// CancelExitTimer 取消已武装的兜底定时器（Shutdown 正常完成时调用）。
// 幂等：未武装或已触发时无副作用。真挂死时 Shutdown 不返回，
// 定时器仍会按 exitTimeout 触发强退。
//
// 成功取消后必须同时复位 exitArmed 与 exitTimer：只置不复位时，
// Run 返回后（GUI 外壳仍存活）再收到 SIGTERM/SIGINT 永远无法重新武装，
// 信号被静默吞掉。已触发（Stop 返回 false）时保持原状，幂等且无副作用。
func CancelExitTimer() {
	exitTimerMu.Lock()
	defer exitTimerMu.Unlock()
	if exitTimer != nil && exitTimer.Stop() {
		exitArmed.Store(false)
		exitTimer = nil
	}
}
