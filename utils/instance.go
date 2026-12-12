package utils

import (
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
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
		if candCfg == "" || normalizeInstancePath(candCfg) != wantCfg {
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
	if configPath == "" {
		configPath = filepath.Join("config", "config.yaml")
	}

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
		proc, err := os.FindProcess(pid)
		if err != nil {
			continue
		}
		if err := proc.Kill(); err != nil {
			slog.Warn("终结旧实例失败", "pid", pid, "err", err)
			continue
		}
		slog.Info("已终结同一配置的旧实例", "pid", pid, "config", configPath)
	}
}
