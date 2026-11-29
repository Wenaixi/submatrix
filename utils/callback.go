package utils

import (
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/Wenaixi/submatrix/config"
)

// ExecuteCallback 执行回调脚本
func ExecuteCallback(successCount int) {
	callbackScript := config.GlobalConfig.CallbackScript
	if callbackScript == "" {
		return
	}

	// 【安全修复 2026-11-10】回调脚本白名单限制：只允许执行 output/ 目录下的脚本。
	// 修掉「配置写 callback-script 指向任意路径 → 检测完成执行任意脚本」的 RCE 链（CRITICAL）。
	// 允许根 = <程序运行目录>/output，同时兼容绝对路径下的 output 目录。
	allowedRoot := filepath.Join("output")
	absScript, err := filepath.Abs(callbackScript)
	if err != nil {
		slog.Error(fmt.Sprintf("回调脚本路径解析失败: %s", callbackScript))
		return
	}
	absRoot, err := filepath.Abs(allowedRoot)
	if err != nil {
		slog.Error(fmt.Sprintf("回调脚本允许根解析失败: %s", allowedRoot))
		return
	}
	// 要求脚本真实路径必须位于 allowedRoot 之内（前缀判断 + 边界分隔符，防 /output-evil 绕过）
	//
	// 必须用 EvalSymlinks 解析软链：filepath.Abs 只做词法绝对化，
	// 若 output/ 下放一个指向 /etc/passwd 或任意脚本的软链，absScript 仍是
	// <cwd>/output/evil.sh，前缀检查会通过，实际执行的却是软链指向的文件。
	// 解析后再比，才能真正保证「跑的是输出目录里的文件」。
	realScript, err := filepath.EvalSymlinks(absScript)
	if err != nil {
		slog.Error(fmt.Sprintf("回调脚本路径解析失败(软链): %s", callbackScript))
		return
	}
	realRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		// 输出目录尚未创建时退回词法根，行为与改动前一致
		realRoot = absRoot
	}
	if realScript != realRoot && !strings.HasPrefix(realScript, realRoot+string(filepath.Separator)) {
		slog.Error(fmt.Sprintf("回调脚本不在允许目录(输出目录)内，已拒绝执行: %s", callbackScript))
		return
	}

	slog.Info("执行回调脚本", "path", realScript)

	// 检查脚本文件是否存在
	// 与执行路径保持一致：统一用 realScript，避免「检查一个文件、执行另一个」。
	if _, err := os.Stat(realScript); os.IsNotExist(err) {
		slog.Error(fmt.Sprintf("回调脚本不存在: %s", realScript))
		return
	}

	// 在非Windows系统上检查并设置执行权限
	if runtime.GOOS != "windows" {
		err := os.Chmod(realScript, 0o755) // rwxr-xr-x 权限
		if err != nil {
			slog.Warn(fmt.Sprintf("设置脚本执行权限失败: %v", err))
		}

		// 检查脚本是否有shebang
		content, err := os.ReadFile(realScript)
		if err == nil && len(content) > 0 {
			hasShebang := false
			if len(content) >= 2 && content[0] == '#' && content[1] == '!' {
				hasShebang = true
			}

			if !hasShebang {
				slog.Warn("脚本缺少shebang行，请在脚本开头添加对应的：#!/bin/bash、#!/bin/sh、#!/usr/bin/env bash 等")
			}
		}
	}

	// 根据操作系统类型选择不同的执行方式
	//
	// 【安全修复 2026-11-30】所有分支一律执行 realScript（EvalSymlinks 解析后
	// 的**真实**路径），而不是 absScript / absPath / 原始配置串。
	//
	// 此前这里有个 TOCTOU 窗口：函数开头（:42-55）用 realScript 通过白名单校验，
	// 而执行用的是词法路径 absScript（filepath.Abs 只做字符串绝对化，不解析软链）。
	// 于是在「校验通过」与「exec 执行」之间，把 output/x.bat 换成一个指向
	// 任意程序的软链，exec 就会跑到白名单之外去。注释里那句
	// 「白名单校验在函数开头已用 absScript 完成」与事实不符——校验用的是 realScript。
	//
	// 改为检查与执行同路径后，这个窗口自然消失。
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		// Windows 系统
		switch ext := strings.ToLower(filepath.Ext(realScript)); ext {
		case ".bat", ".cmd":
			cmd = exec.Command("cmd", "/C", realScript)

		case ".ps1":
			// 使用 -ExecutionPolicy Bypass 绕过执行策略限制
			cmd = exec.Command("powershell", "-ExecutionPolicy", "Bypass", "-File", realScript)

		default:
			cmd = exec.Command(realScript)
		}

		// 设置工作目录为脚本真实所在目录
		cmd.Dir = filepath.Dir(realScript)
	} else {
		// Unix/Linux/MacOS 系统
		cmd = exec.Command(realScript)
		cmd.Dir = filepath.Dir(realScript)
	}

	// 设置环境变量，传递成功节点数量
	cmd.Env = append(os.Environ(), fmt.Sprintf("SUCCESS_COUNT=%d", successCount))

	// 执行命令
	output, err := cmd.CombinedOutput()
	if err != nil {
		slog.Error(fmt.Sprintf("执行回调脚本失败: %v, 输出: %s", err, string(output)))
		return
	}
	slog.Info("回调脚本执行成功")
}
