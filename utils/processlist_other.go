//go:build !windows

package utils

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// listProcessInstances 扫 /proc 取同名进程的 PID、可执行路径与命令行。
//
// 非 Windows 上 PurgeStaleInstances 不会调用它（POSIX 允许覆盖正在运行的 exe，
// 没有「必须终结旧实例」的动机），保留实现是为了让判据逻辑在两端都能编译与审查。
func listProcessInstances() ([]processInstance, error) {
	selfExe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	name := filepath.Base(selfExe)

	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}

	var insts []processInstance
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		exePath, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", pid))
		if err != nil {
			continue
		}
		if filepath.Base(exePath) != name {
			continue
		}
		rawCmdline, _ := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
		// /proc/<pid>/cmdline 用 NUL 分隔参数，换成空格后才好按参数切分
		cmdline := strings.ReplaceAll(string(rawCmdline), string(rune(0)), " ")
		insts = append(insts, processInstance{
			PID:     pid,
			ExePath: exePath,
			Cmdline: cmdline,
		})
	}
	return insts, nil
}
