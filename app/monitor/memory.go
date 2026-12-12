// Package monitor 内存监控
package monitor

import (
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	human "github.com/docker/go-units"
)

// StartMemoryMonitor 启动内存监控
func StartMemoryMonitor() {
	// mihomo的内存问题解决不了，所以加个内存限制自动重启
	// 解决了，暂时保留逻辑
	if limit := os.Getenv("SUB_CHECK_MEM_LIMIT"); limit != "" {
		memoryLimit, err := human.FromHumanSize(limit)
		if err != nil {
			slog.Error("内存限制参数错误", "error", err)
			return
		}

		if memoryLimit == 0 {
			return
		}

		go func() {
			for {
				time.Sleep(30 * time.Second)
				// 已处理（成功重启或明确放弃）就停止轮询：继续每 30 秒撞同一
				// 条件只会反复尝试启动新进程并刷日志。
				if checkMemory(uint64(memoryLimit)) {
					return
				}
			}
		}()
	}

	// 添加内存使用情况监控
	if strings.ToLower(os.Getenv("SUB_CHECK_MEM_MONITOR")) != "" {
		go func() {
			var m runtime.MemStats
			ticker := time.NewTicker(30 * time.Second)
			defer ticker.Stop()

			for range ticker.C {
				runtime.ReadMemStats(&m)
				slog.Info("内存使用情况",
					"Alloc", formatBytes(m.Alloc),
					"TotalAlloc", formatBytes(m.TotalAlloc),
					"Sys", formatBytes(m.Sys),
					"HeapAlloc", formatBytes(m.HeapAlloc),
					"HeapSys", formatBytes(m.HeapSys),
					"HeapInuse", formatBytes(m.HeapInuse),
					"HeapIdle", formatBytes(m.HeapIdle),
					"HeapReleased", formatBytes(m.HeapReleased),
					"HeapObjects", m.HeapObjects,
					"StackInuse", formatBytes(m.StackInuse),
					"StackSys", formatBytes(m.StackSys),
					"MSpanInuse", formatBytes(m.MSpanInuse),
					"MSpanSys", formatBytes(m.MSpanSys),
					"MCacheInuse", formatBytes(m.MCacheInuse),
					"MCacheSys", formatBytes(m.MCacheSys),
					"BuckHashSys", formatBytes(m.BuckHashSys),
					"GCSys", formatBytes(m.GCSys),
					"OtherSys", formatBytes(m.OtherSys),
					"NextGC", formatBytes(m.NextGC),
					"LastGC", time.Unix(0, int64(m.LastGC)).Format("15:04:05"),
					"PauseTotalNs", m.PauseTotalNs,
					"NumGC", m.NumGC,
					"NumForcedGC", m.NumForcedGC,
					"GCCPUFraction", m.GCCPUFraction,
				)
			}
		}()
	}
}

// checkMemory 检查内存使用情况。
//
// 返回 true 表示「本轮已处理完」（成功拉起新进程，或明确放弃），
// 调用方据此停止轮询，不再每 30 秒重复尝试。
//
// 【修复 2026-12-12】退出的时机从「无条件」改为「仅重启成功后」。
// 原实现里 getSelfCommand 返回 nil（os.Executable 失败）与 cmd.Start() 失败
// 两条分支都只打日志、不 return，直接落到 os.Exit(1)：没有任何进程在跑，
// 裸机/桌面部署就此消失 —— 与「超限自动重启」的目的正好相反。
func checkMemory(memoryLimit uint64) bool {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	currentUsage := m.HeapAlloc + m.StackInuse
	if currentUsage <= memoryLimit {
		return false
	}

	metadata := m.Sys - m.HeapSys - m.StackSys
	heapFrag := m.HeapInuse - m.HeapAlloc
	approxRSS := m.HeapAlloc + m.StackInuse + metadata + heapFrag
	slog.Warn("内存超过使用限制",
		"rss", human.HumanSize(float64(approxRSS)),
		"metadata", human.HumanSize(float64(metadata)),
		"heapFrag", human.HumanSize(float64(heapFrag)),
		"limit", human.HumanSize(float64(memoryLimit)))

	// 重新启动自己
	cmd := selfCommandFn()
	if cmd == nil {
		slog.Error("内存超限但无法构造重启命令，已放弃自动重启（需要外部 supervisor 兜底）")
		return true
	}
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		slog.Error("内存超限但新进程启动失败，已放弃自动重启", "err", err)
		return true
	}

	slog.Warn("因内存超限已启动新进程，本进程退出",
		"newpid", cmd.Process.Pid,
		"提示", "二进制用户如果需要关闭请关闭此窗口/终端")
	os.Exit(1)
	return true
}

// selfCommandFn 是 getSelfCommand 的可替换入口。
//
// 单独抽成变量只为可测：让测试注入「必然拿不到命令 / 必然启动失败」的两种情况，
// 断言 checkMemory 在重启失败时不得退出进程。生产代码路径不经过任何分支判断。
var selfCommandFn = getSelfCommand

// getSelfCommand 获取当前程序路径和参数
func getSelfCommand() *exec.Cmd {
	exePath, err := os.Executable()
	if err != nil {
		slog.Error("获取可执行文件路径失败:", "error", err)
		return nil
	}
	args := os.Args[1:] // 获取参数（不包括程序名）
	slog.Warn("🔄 进程即将重启...", "path", exePath, "args", args)
	return exec.Command(exePath, args...)
}

// formatBytes 将字节数格式化为人类可读的形式
func formatBytes(bytes uint64) string {
	const unit = 1024
	if bytes < unit {
		return fmt.Sprintf("%d B", bytes)
	}
	div, exp := uint64(unit), 0
	for n := bytes / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.2f %cB", float64(bytes)/float64(div), "KMGTPE"[exp])
}
