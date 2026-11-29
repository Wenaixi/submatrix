package utils

import (
	"log/slog"
	"os"
	"os/signal"
	"sync/atomic"
	"syscall"
	"time"
)

var ctrlCOccurred atomic.Bool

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
)

func SetupSignalHandler(forceClose *atomic.Bool, checking *atomic.Bool) <-chan struct{} {
	slog.Debug("设置信号处理器")

	stop := make(chan struct{})

	ctrlCSigChan := make(chan os.Signal, 1)
	signal.Notify(ctrlCSigChan, syscall.SIGINT, syscall.SIGTERM)

	hubSigChan := make(chan os.Signal, 1)
	signal.Notify(hubSigChan, syscall.SIGHUP)

	go func() {
		for sig := range ctrlCSigChan {
			slog.Debug("收到中断信号", "sig", sig)

			if checking.Load() {
				if ctrlCOccurred.CompareAndSwap(false, true) {
					forceClose.Store(true)
					slog.Warn("已发送停止检测信号，正在等待结果收集。再次按 Ctrl+C 将立即退出程序")
					continue
				}
			}

			// 立即调用 ShutdownHook
			if ShutdownHook != nil {
				ShutdownHook()
			}
			select {
			case <-stop:
			default:
				close(stop)
			}

			// 保险：5s 后强制退出,如果二次ctrl+c,会直接退出
			time.AfterFunc(5*time.Second, func() {
				if BeforeExitHook != nil {
					BeforeExitHook() // 调用 app 注册的清理逻辑
				}
				os.Exit(0)
			})
		}
	}()

	go func() {
		for sig := range hubSigChan {
			slog.Info("收到 HUB 信号", "sig", sig)
			forceClose.Store(true)
			slog.Info("HUB 模式: 已设置强制关闭标志，任务将自动结束，程序继续运行")
		}
	}()

	return stop
}
