//go:build windows

package utils

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// processEnumTimeout 是 PowerShell 枚举的硬上限（GLUE-6）：WMI/CIM 挂死不能
// 让每次 Windows 启动无限停滞。超时走既有错误路径（调用方据此一个都不杀）。
var processEnumTimeout = 5 * time.Second

// listProcessInstances 一次取回同名进程的 PID、可执行路径与命令行。
//
// 不用 tasklist：它只给镜像名，拿不到可执行路径，而可执行路径正是
// 「只杀本程序」判据的关键。PowerShell 不可用 / 查询失败时返回错误，
// 调用方据此一个都不杀（宁可留冲突，不可误杀）。
func listProcessInstances() ([]processInstance, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	// 单引号转义：镜像名理论上可能带 ' ，拼进 WQL 前必须先转义
	name := strings.ReplaceAll(filepath.Base(exe), "'", "''")

	// -InputObject 接整个数组：管道形态下单元素数组会被 ConvertTo-Json 压成
	// 单个 JSON 对象（不是数组），Go 侧按 []struct 反序列化必然失败，
	// 而单实例启动（最常见路径）恰好只有一个同名进程。
	script := fmt.Sprintf(
		"ConvertTo-Json -InputObject @(Get-CimInstance Win32_Process -Filter \"Name='%s'\" | Select-Object ProcessId,ExecutablePath,CommandLine) -Compress",
		name,
	)

	ctx, cancel := context.WithTimeout(context.Background(), processEnumTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "powershell", "-NoProfile", "-NonInteractive", "-Command", script).Output()
	if err != nil {
		return nil, fmt.Errorf("调用 PowerShell 枚举进程失败: %w", err)
	}

	var rows []struct {
		ProcessID      int    `json:"ProcessId"`
		ExecutablePath string `json:"ExecutablePath"`
		CommandLine    string `json:"CommandLine"`
	}
	if err := json.Unmarshal(out, &rows); err != nil {
		return nil, fmt.Errorf("解析进程列表失败: %w", err)
	}

	insts := make([]processInstance, 0, len(rows))
	for _, r := range rows {
		insts = append(insts, processInstance{PID: r.ProcessID, ExePath: r.ExecutablePath, Cmdline: r.CommandLine})
	}
	return insts, nil
}
