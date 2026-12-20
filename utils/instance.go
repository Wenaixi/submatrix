package utils

import (
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// processInstance 是一个「可能是本程序上一实例」的候选进程。
type processInstance struct {
	PID     int
	ExePath string
	Cmdline string
}

// selectStaleInstances 挑出应当终结的旧实例：同一可执行文件 + 同一配置文件 + 非自身。
//
// 判据选型（本条修复的核心，改这里前先读完）：
//   - 进程名判据（历史实现）：会连「同名但装在别处」的其他程序一起杀，属误杀；
//   - 端口判据：端口被占不一定被本程序占，仍要反查 PID 与归属，逻辑更绕、同样需要对端信息；
//   - 可执行路径 + 配置文件路径：两者都相同，才确定是「同一个实例的上一份进程」。
//     只比可执行路径会杀掉带 -f 指定另一份配置的第二实例（受支持的多实例用法），
//     只比配置路径则会把任何同名命令行参数的其他程序卷进来。
//
// 拿不到对端可执行路径或配置路径时一律跳过：宁可留一个端口冲突
// （现象明显、日志清楚、用户可自行处理），也不能静默干掉不相关的进程。
func selectStaleInstances(cands []processInstance, selfPID int, selfExe, selfCfg string) []int {
	if selfExe == "" || selfCfg == "" {
		return nil
	}
	wantExe := normalizeInstancePath(selfExe)
	wantCfg := normalizeInstancePath(selfCfg)

	var targets []int
	for _, c := range cands {
		if c.PID <= 0 || c.PID == selfPID {
			continue
		}
		if c.ExePath == "" || normalizeInstancePath(c.ExePath) != wantExe {
			continue
		}
		candCfg := configPathFromCmdline(c.Cmdline)
		// 相对 -f 不可验证：对端进程的 cwd 无从得知，按本进程 cwd 归一只是猜测。
		// sameInstanceIdentity 同样拒绝它；两处口径必须一致，否则会出现
		// 「选中了却永远在身份复验处中止」的静默失效。
		if candCfg == "" || !filepath.IsAbs(candCfg) || normalizeInstancePath(candCfg) != wantCfg {
			continue
		}
		targets = append(targets, c.PID)
	}
	return targets
}

// normalizeInstancePath 统一绝对路径与大小写（Windows 路径不区分大小写）。
func normalizeInstancePath(p string) string {
	if p == "" {
		return ""
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		abs = p
	}
	abs = filepath.Clean(abs)
	if runtime.GOOS == "windows" {
		return strings.ToLower(abs)
	}
	return abs
}

// configPathFromCmdline 取出命令行里 -f 的值，支持 -f=x、-f x、-f "带空格的路径"。
//
// 取不到返回空串：调用方据此跳过。不猜「默认 config/config.yaml」，
// 因为对端进程的工作目录无从得知，猜错就等于给了自己一个误杀理由。
func configPathFromCmdline(cmdline string) string {
	fields := splitCmdline(cmdline)
	for i, f := range fields {
		switch {
		case f == "-f" || f == "--f":
			if i+1 < len(fields) {
				return fields[i+1]
			}
		case strings.HasPrefix(f, "-f=") || strings.HasPrefix(f, "--f="):
			return f[strings.IndexByte(f, '=')+1:]
		}
	}
	return ""
}

// splitCmdline 按空白切分并去掉双引号，让带空格的路径能还原成一个参数。
func splitCmdline(s string) []string {
	var out []string
	var cur strings.Builder
	inQuote := false
	for _, r := range s {
		switch {
		case r == '"':
			inQuote = !inQuote
		case (r == ' ' || r == '	') && !inQuote:
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteRune(r)
		}
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

// purgeGraceTimeout 是优雅停机等待上限：旧实例收到停止信号后等这么久，
// 仍未退出才强杀。短到不拖慢启动，又给旧实例留落盘/关端口的时间。
var purgeGraceTimeout = 3 * time.Second

// GLUE-5/6：身份复验间隔与枚举错峰。宽限期里不再每 100ms 全量重枚举
// （每次都 spawn 一个 PowerShell，慢环境下雪上加霜）；改为不低于
// purgeReenumInterval 才刷一次清单，中间用 PID 存活快照判断。
var purgeReenumInterval = 500 * time.Millisecond

// listInstancesForPurge 是枚举接缝，只为测试注入（GLUE-5/6 回归）。
var listInstancesForPurge = listProcessInstances

// sameInstanceIdentity 复用 selectStaleInstances 的口径判断单个候选仍是目标实例。
func sameInstanceIdentity(c processInstance, selfExe, selfCfg string) bool {
	if c.ExePath == "" || normalizeInstancePath(c.ExePath) != normalizeInstancePath(selfExe) {
		return false
	}
	candCfg := configPathFromCmdline(c.Cmdline)
	if candCfg == "" {
		return false
	}
	// GLUE-5③：相对 -f 路径不可验证（对端 cwd 无从得知），跳过同配置判定，
	// 而不是以本进程 cwd Abs 后硬比。
	if !filepath.IsAbs(candCfg) {
		return false
	}
	return normalizeInstancePath(candCfg) == normalizeInstancePath(selfCfg)
}

// identityStillStale 动手前/强杀前重验：重新枚举，pid 仍在且身份仍匹配才放行。
// 枚举失败按决策中止终止（宁可留冲突，不可误杀）。
func identityStillStale(pid int, selfExe, selfCfg string) (alive bool, matched bool) {
	cands, err := listInstancesForPurge()
	if err != nil {
		return false, false
	}
	for _, c := range cands {
		if c.PID == pid {
			return true, sameInstanceIdentity(c, selfExe, selfCfg)
		}
	}
	return false, false
}

// terminateStaleInstance 先尝试优雅停机（发停止信号），短超时未退出再强杀。
//
// 无 IPC 通道时（同 exe 同配置的旧实例之间没有约定的控制协议），
// 优雅停机的唯一手段就是操作系统信号；信号发不出去或对方不响应时走 Kill。
// Kill 是破坏性语义：无落盘、无关端口清理，可能留下半截产物。
// 本函数保留该语义并明确声明：正常路径先信号后等待，强杀只在超时兜底。
// GLUE-5：信号前与 Kill 前各重验一次身份，PID 被回收且身份已变即中止。
func terminateStaleInstance(pid int, selfExe, selfCfg string) {
	alive, matched := identityStillStale(pid, selfExe, selfCfg)
	if !alive {
		return
	}
	if !matched {
		slog.Warn("旧实例身份已变（PID 可能被回收），中止终结", "pid", pid)
		return
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		return
	}
	// 尝试优雅停机：Windows 下 Signal(os.Interrupt) 只能终止进程、没有 POSIX
	// SIGTERM 语义，调用其本身即接近强杀；真优雅停机需 IPC，本批不引入。
	// 这里保留「先信号、等短超时、再 Kill」的结构：信号失败或超时都落到 Kill。
	_ = proc.Signal(os.Interrupt)
	deadline := time.Now().Add(purgeGraceTimeout)
	lastEnum := time.Now()
	aliveNow := true
	for time.Now().Before(deadline) {
		// GLUE-6②：枚举刷新不低于间隔，避免每 100ms 全量 spawn PowerShell。
		if time.Since(lastEnum) >= purgeReenumInterval {
			lastEnum = time.Now()
			a, m := identityStillStale(pid, selfExe, selfCfg)
			aliveNow = a
			if !a {
				return // 旧实例已退出（或 PID 已不在清单）
			}
			if !m {
				slog.Warn("旧实例身份已变（PID 可能被回收），中止强杀", "pid", pid)
				return
			}
			continue
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !aliveNow {
		return
	}
	// Kill 前最后再验一次身份。
	alive, matched = identityStillStale(pid, selfExe, selfCfg)
	if !alive {
		return
	}
	if !matched {
		slog.Warn("旧实例身份已变（PID 可能被回收），中止强杀", "pid", pid)
		return
	}
	slog.Warn("旧实例优雅停机超时，强制终结（破坏性）", "pid", pid)
	if err := proc.Kill(); err != nil {
		slog.Warn("终结旧实例失败", "pid", pid, "err", err)
	}
}

// processAliveToday 判断 pid 是否还活着（Windows）。
//
// 不用 Signal 探活：Windows 上 Process.Signal 对非 Kill 信号无 POSIX 语义、
// 对死进程也可能不报错，用它探活要么误判要么误杀。改为重新枚举进程清单
// 看 pid 是否还在——枚举即是探活的真值来源，无副作用。
// 枚举失败时保守判「还活着」：宁可多等到超时后走 Kill，也不因枚举失败
// 误判已退出而跳过对真实旧实例的清理。
// 终止路径不再用它（GLUE-5 改走 identityStillStale 的身份复验）；
// 保留仅作「仅存活」语义的历史调用方/测试兼容，其行为不变。
func processAliveToday(pid int) bool {
	cands, err := listInstancesForPurge()
	if err != nil {
		return true
	}
	for _, c := range cands {
		if c.PID == pid {
			return true
		}
	}
	return false
}

// PurgeStaleInstances 终结「同一程序、同一配置」的旧实例。
//
// 只在 Windows 上执行：那里可执行文件被占用会让更新/重启失败，
// 历史实现因此引入这个清理动作。
//
// 必须在 flag.Parse 之后调用（判据要看配置文件路径），
// 这也是它从 init() 挪出来的原因：init 早于参数解析，那里永远拿不到 -f。
func PurgeStaleInstances(configPath string) {
	if runtime.GOOS != "windows" {
		return
	}
	configPath = resolveInstanceConfigPath(configPath)

	selfExe, err := os.Executable()
	if err != nil {
		slog.Error("获取程序自身路径失败，跳过旧实例清理", "err", err)
		return
	}

	cands, err := listProcessInstances()
	if err != nil {
		// 拿不到进程清单时什么都不杀：误杀的代价远高于留一个冲突实例
		slog.Warn("枚举同名进程失败，跳过旧实例清理", "err", err)
		return
	}

	for _, pid := range selectStaleInstances(cands, os.Getpid(), selfExe, configPath) {
		terminateStaleInstance(pid, selfExe, configPath)
		slog.Info("已终结同一配置的旧实例", "pid", pid, "config", configPath)
	}
}

// resolveInstanceConfigPath 返回旧实例身份判定用的配置路径。
//
// 不传 -f 时必须用程序真实的配置位置（<exeDir>/config/config.yaml），
// 而不是 cwd 下的同名相对路径：进程的启动目录与程序目录可以完全不同
// （快捷方式、服务、计划任务），用 cwd 会让默认部署下的旧实例清理永远匹配不到。
func resolveInstanceConfigPath(configPath string) string {
	if configPath != "" {
		return configPath
	}
	return filepath.Join(GetPrivateStorageDir(), "config", "config.yaml")
}
