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
// app Shutdown 现行最坏约 5.5s（单一 5s 总 deadline 统管 cron 等待、
// checking 等待与 HTTP 关闭，外加 500ms 收尾，与 app.go shutdownDeadline
// 同口径），已落在 8s 兜底之内。兜底定时器仍在 Shutdown 完成时通过
// CancelExitTimer 取消：正常停机不被砍。取消后不再兜底（R2-4）：
// 兜底靠 8s 先行于 Shutdown 完成前这段窗口，窗口自信号到达起算。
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
	ShutdownHook   func()
	// ShutdownDoneHook 在 Shutdown 返回后调用，用于取消兜底定时器。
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
				slog.Warn("已发送停止检测信号，正在等待结果收集。再次按 Ctrl+C 将立即退出程序")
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

	if exitArmed.CompareAndSwap(false, true) {
		t := time.AfterFunc(exitTimeout, func() {
			if BeforeExitHook != nil {
				BeforeExitHook() // 调用 app 注册的清理逻辑
			}
			exitFunc(0)
		})
		exitTimerMu.Lock()
		exitTimer = t
		exitTimerMu.Unlock()
	}

	shutdownOnce.Do(func() {
		if ShutdownHook == nil {
			return
		}
		go func() {
			ShutdownHook()
			if ShutdownDoneHook != nil {
				ShutdownDoneHook()
			}
		}()
	})
}

// CancelExitTimer 取消已武装的兜底定时器（Shutdown 正常完成时调用）。
// 幂等：未武装或已触发时无副作用。真挂死时 Shutdown 不返回，
// 定时器仍会按 exitTimeout 触发强退。
func CancelExitTimer() {
	exitTimerMu.Lock()
	t := exitTimer
	exitTimerMu.Unlock()
	if t != nil {
		t.Stop()
	}
}
