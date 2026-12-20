// Package monitor 内存监控
package monitor

import (
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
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
	// APPCORE-03：Start 前先删陈旧就绪文件（上次交接残留），否则固定路径
	// 首圈轮询即误判就绪。不存在不报错。
	_ = os.Remove(readyPathFunc(0))
	startTime := time.Now()
	if err := cmd.Start(); err != nil {
		slog.Error("内存超限但新进程启动失败，已放弃自动重启", "err", err)
		return true
	}
	pid := cmd.Process.Pid
	// 子进程死亡通道：Start 后立刻 Wait，旧进程靠它确认子进程真死了
	// （FindProcess 在 Windows 上对任何 pid 都不报错，是恒真判据的根）。
	dead := make(chan struct{})
	cmdDone.Store(&dead)
	go func() {
		_ = cmd.Wait()
		close(dead)
	}()

	// r8appcore-2：新进程未就绪旧进程不得退。判据只认新进程自写就绪文件
	// 且子进程未死（wait chan 已关即判死）。端口自探已删：旧进程探自己
	// 端口恒连得上，是恒真判据；新进程与旧进程同端口，旧进程不退它就
	// 绑不上。APPCORE-02：新进程先写就绪文件（「监听已初始化、将重试绑
	// 端口」），旧进程据此退出释放端口，子进程绑端口重试窗口 40s。
	if !waitNewProcessReadyFrom(pid, startTime) {
		slog.Error("内存超限重启：新进程未在超时内就绪，本进程继续服务待下轮重试（不终止轮询）",
			"newpid", pid)
		// APPCORE-02：等待失败先回收子进程再返回，禁止把未就绪子进程留在
		// 外面继续 Run()（它绑不上端口、又可能已触发首轮检测写产物）。
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		select {
		case <-dead:
		case <-time.After(5 * time.Second):
			slog.Warn("回收未就绪子进程超时（已发 Kill）", "newpid", pid)
		}
		return false
	}

	slog.Warn("因内存超限已启动新进程，本进程退出",
		"newpid", cmd.Process.Pid,
		"提示", "二进制用户如果需要关闭请关闭此窗口/终端")
	os.Exit(1)
	return true
}

// r8appcore-2 就绪文件：放在进程可执行文件同目录（与配置同盘），WriteReadyFile
// 临时文件+rename 原子写。NEW-4：等待端固定 readyPathFunc(0)（生产走
// SUB_CHECK_MEM_READY_FILE 环境变量、同源注入），不再用 pid 路径；
// defaultReadyPath(pid>0) 仅保留排查，等待端不用。找不到可执行目录时回退
// 系统临时目录。测试可经 readyPathFunc 替换为 tempdir 路径，替身只替换
// 「就绪文件是否存在」这一外部信号，不替换等待本体。
func defaultReadyPath(pid int) string {
	dir := ""
	if exe, err := os.Executable(); err == nil {
		dir = filepath.Dir(exe)
	}
	if dir == "" {
		dir = os.TempDir()
	}
	// pid>0 时带 pid 后缀便于排查；pid==0 用固定名（Start 前 pid 未知，
	// 旧进程与新进程须对同一路径）。NEW-4：等待端固定 readyPathFunc(0)，
	// 不再以子进程 pid 路径优先；pid 分支仅保留排查。
	if pid > 0 {
		return filepath.Join(dir, fmt.Sprintf("submatrix-ready-%d.txt", pid))
	}
	return filepath.Join(dir, "submatrix-ready.txt")
}

// readyPathFunc 供测试注入 tempdir 就绪路径；生产走 defaultReadyPath。
// 环境变量 SUB_CHECK_MEM_READY_FILE 为新进程自报的固定路径（Start 前注入），
// 优先于 pid 路径，保证两边对齐。
var readyPathFunc = func(pid int) string {
	if v := strings.TrimSpace(os.Getenv("SUB_CHECK_MEM_READY_FILE")); v != "" {
		return v
	}
	return defaultReadyPath(pid)
}

// WriteReadyFile 原子写就绪文件：唯一临时文件写满+Sync+rename，读侧
// 永远只看到完整文件或不存在，不会看到半截。
func WriteReadyFile(path string) error {
	dir := filepath.Dir(path)
	if dir == "" {
		dir = "."
	}
	f, err := os.CreateTemp(dir, filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("创建就绪临时文件失败: %w", err)
	}
	tmp := f.Name()
	defer func() { _ = os.Remove(tmp) }()
	if _, err := f.WriteString(fmt.Sprintf("%d %s\n", os.Getpid(), time.Now().Format(time.RFC3339Nano))); err != nil {
		_ = f.Close()
		return fmt.Errorf("写入就绪文件失败: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("同步就绪文件失败: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("关闭就绪文件失败: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("发布就绪文件失败: %w", err)
	}
	// 就绪文件是同机握手信号（旧进程轮询等它出现）：加一次目录 Sync
	// 让 rename 对掉电也可见；失败只记 Warn，不回滚已发布结果。
	if d, derr := os.Open(dir); derr == nil {
		if serr := d.Sync(); serr != nil && runtime.GOOS != "windows" {
			slog.Warn("就绪文件目录同步失败", "dir", dir, "err", serr)
		}
		_ = d.Close()
	}
	return nil
}

// MarkReady 若环境变量给了就绪文件路径则原子写之；未给则 no-op。
// NEW-4：唯一调用点在 app/server.go 监听 goroutine 的 net.Listen 重试循环
// 之前（APPCORE-02：先就绪、后重试绑端口，40s 重试窗口覆盖旧进程退出）。
// 「等绑成功才写就绪」是死锁，切勿改回（server.go 注释同口径）。
func MarkReady() {
	p := strings.TrimSpace(os.Getenv("SUB_CHECK_MEM_READY_FILE"))
	if p == "" {
		return
	}
	if err := WriteReadyFile(p); err != nil {
		slog.Error("写就绪文件失败，旧进程将继续等待至超时", "err", err)
	}
}

// cmdDone 是最近一次重启子进程的死亡通道（Wait 完成后关闭）。
// ponytail: 单进程单次重启，单槽足够；并发重启需求出现再改 map。
var cmdDone atomic.Value // *chan struct{}

// waitNewProcessReady 等新进程就绪文件出现且子进程未死（r8appcore-2）。
//
// APPCORE-02：等待路径统一为 readyPathFunc(0)（与子进程注入的固定路径
// 同源），不再用 pid 路径——旧进程等 pid 路径而子进程写固定路径，路径
// 不对齐必超时。
// APPCORE-03：内容须 pid==子进程 pid 且时间戳不早于本次 Start，两条都
// 满足才算就绪（固定路径文件上次交接残留时内容是旧 pid/旧时间）。
// 超时变量可被测试替换为短值。
var waitNewProcessReady = func(pid int) bool {
	return waitNewProcessReadyFrom(pid, time.Time{})
}

// waitNewProcessReadyFrom 是 checkMemory 实际使用、且测试可替换的就绪等待入口。
//
// app-core-4：此前只有 waitNewProcessReady 是可替换变量，而生产代码直接调用
// 本函数，注入的替身从未生效（测试靠真实等待超时碰巧通过）。现在两个入口
// 共用同一个可替换实现。
var waitNewProcessReadyFrom = func(pid int, startedAt time.Time) bool {
	path := readyPathFunc(0)
	deadline := time.Now().Add(newProcessReadyTimeout)
	for time.Now().Before(deadline) {
		if !processAlive(pid) {
			return false
		}
		if data, err := os.ReadFile(path); err == nil {
			if readyFileCurrent(data, pid, startedAt) {
				return true
			}
		}
		time.Sleep(newProcessReadyPoll)
	}
	return false
}

// readyFileCurrent 校验就绪文件内容是否为本次子进程所写：格式 "<pid> <RFC3339Nano>"。
// startedAt 为零值（直接调 waitNewProcessReady 的旧测试口径）时只校验 pid。
func readyFileCurrent(data []byte, pid int, startedAt time.Time) bool {
	selfPid, ts, ok := parseReadyFile(data)
	if !ok {
		return false
	}
	if selfPid != pid {
		return false
	}
	if !startedAt.IsZero() && ts.Before(startedAt) {
		return false
	}
	return true
}

func parseReadyFile(data []byte) (int, time.Time, bool) {
	fields := strings.Fields(string(data))
	if len(fields) != 2 {
		return 0, time.Time{}, false
	}
	var pid int
	if _, err := fmt.Sscanf(fields[0], "%d", &pid); err != nil {
		return 0, time.Time{}, false
	}
	ts, err := time.Parse(time.RFC3339Nano, fields[1])
	if err != nil {
		return 0, time.Time{}, false
	}
	return pid, ts, true
}

// processAlive 判断 pid 是否仍在运行（真探活）。
//
// 优先看最近重启的死亡通道：通道已关 = 子进程已退出，这在 Windows
// 上最可靠（FindProcess 对任何 pid 都不报错）。无通道记录时发信号 0
// 探活：POSIX 上不存在的进程返回 ESRCH，Windows 上 Signal(0) 无语义
// 故只作辅助——真正判据仍是死亡通道 + 就绪文件。
// pid<=0 视为不存在。测试可经此变量注入替身（外部信号，非本体）。
var processAlive = func(pid int) bool {
	if pid <= 0 {
		return false
	}
	if v := cmdDone.Load(); v != nil {
		if ch, ok := v.(*chan struct{}); ok && ch != nil {
			select {
			case <-*ch:
				return false
			default:
				return true
			}
		}
	}
	p, err := os.FindProcess(pid)
	if err != nil || p == nil {
		return false
	}
	// Signal(0) 探活：POSIX 真探活；Windows 上不报错也可能不存在，
	// 故此处仅辅助，死亡通道已保证重启路径的真值。
	if err := p.Signal(syscall.Signal(0)); err != nil {
		return false
	}
	return true
}

var (
	// newProcessReadyTimeout / newProcessReadyPoll 可被测试替换为短值。
	newProcessReadyTimeout = 30 * time.Second
	newProcessReadyPoll    = 200 * time.Millisecond
)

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
	cmd := exec.Command(exePath, args...)
	// 就绪文件路径须在 Start 前经环境变量传给新进程：新进程 pid 尚未知，
	// 故按「旧进程 pid+1」不可靠——改为固定名 + 新进程自写时带上自身 pid，
	// 旧进程按 readyPathFunc(0) 的固定路径等。固定路径保证两边对齐。
	cmd.Env = append(os.Environ(),
		"SUB_CHECK_MEM_READY_FILE="+readyPathFunc(0),
		"SUB_CHECK_MEM_RESTARTED=1")
	return cmd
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
