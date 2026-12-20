package utils

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Wenaixi/submatrix/config"
)

// CallbackTimeout 是回调脚本的执行上限。
//
// 5 分钟的依据：回调脚本在实践里负责推送通知、触发外部重载，
// 属「该在秒级完成」的动作；5 分钟覆盖冷启动 + 慢网络，
// 又不至于让 ExecuteCallback 把整轮检测的收尾无限期挂住。
//
// 不做成配置项：真正的用户语义是 callback-script 指向哪个脚本，
// 超时只是防挂死的保险；加一个可调键等于允许把保险调没，得不偿失。
// 声明为变量只为让测试缩短它。
var CallbackTimeout = 5 * time.Minute

// callbackWaitDelay 是「超时后还等多久让管道收尾」。
//
// 这是本条最容易漏掉的一环：exec.CommandContext 到点只杀直接子进程，
// 孙进程持有的 stdout/stderr 管道不关，CombinedOutput 会继续等管道 —— 表现为「改了还是卡」。
var callbackWaitDelay = 5 * time.Second

// callbackGOOS 是按哪个平台解释回调脚本路径的口径。
// 抽成变量只为让非 Windows 平台也能覆盖 Windows 专属的 cmd 元字符拒绝分支；
// 生产恒为 runtime.GOOS，不得被配置或外部输入改写。
var callbackGOOS = runtime.GOOS

// ExecuteCallback 执行回调脚本。
//
// 返回 error 而不是静默失败：脚本超时/失败是「本轮结果没有投递出去」，
// 调用方即使忽略返回值，也能在日志里看到与非零退出对应的原因。
func ExecuteCallback(successCount int) error {
	callbackScript := config.GlobalConfig.CallbackScript
	if callbackScript == "" {
		return nil
	}

	// 【安全修复 2026-11-10】回调脚本白名单限制：只允许执行输出目录下的脚本。
	// 修掉「配置写 callback-script 指向任意路径 → 检测完成执行任意脚本」的 RCE 链（CRITICAL）。
	// 允许根必须与真实产物目录同源（见 resolveCallbackOutputDir），
	// 不能硬编码 cwd/output：进程启动目录未必等于程序目录。
	allowedRoot := resolveCallbackOutputDir()
	absScript, err := filepath.Abs(callbackScript)
	if err != nil {
		slog.Error(fmt.Sprintf("回调脚本路径解析失败: %s", callbackScript))
		return err
	}
	absRoot, err := filepath.Abs(allowedRoot)
	if err != nil {
		slog.Error(fmt.Sprintf("回调脚本允许根解析失败: %s", allowedRoot))
		return err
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
		return err
	}
	realRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		// 输出目录尚未创建时退回词法根，行为与改动前一致
		realRoot = absRoot
	}
	if realScript != realRoot && !strings.HasPrefix(realScript, realRoot+string(filepath.Separator)) {
		slog.Error(fmt.Sprintf("回调脚本不在允许目录(输出目录)内，已拒绝执行: %s", callbackScript))
		return fmt.Errorf("回调脚本不在允许目录内: %s", callbackScript)
	}

	// Windows 的 cmd /C 会解释 % ^ & | < > " 与换行（%VAR% 展开、&| 串联命令），
	// 路径里出现这些字符即拒绝执行，避免脚本路径本身成为命令注入点。
	if callbackGOOS == "windows" && hasWindowsCmdMeta(realScript) {
		slog.Error(fmt.Sprintf("回调脚本路径包含 Windows cmd 元字符，已拒绝执行: %s", realScript))
		return fmt.Errorf("回调脚本路径包含 Windows cmd 元字符: %s", realScript)
	}

	slog.Info("执行回调脚本", "path", realScript)

	// 检查脚本文件是否存在
	// 与执行路径保持一致：统一用 realScript，避免「检查一个文件、执行另一个」。
	if _, err := os.Stat(realScript); os.IsNotExist(err) {
		slog.Error(fmt.Sprintf("回调脚本不存在: %s", realScript))
		return err
	}

	// 在非Windows系统上检查并设置执行权限：只在缺属主执行位时补，不无条件 Chmod 0755
	// （无条件 chmod 会把 0600 的私密脚本改成全局可读，扩大暴露面）。TOCTOU 残余窗口：
	// 本函数已用 EvalSymlinks 解析出 realScript 并在全部执行分支统一使用同一真实路径
	// （见下方执行段），校验与执行路径一致；但「校验通过 → os.Stat/Chmod → exec」之间
	// 文件仍可被同目录写权限者替换，此窗口在当前单机自托管模型下判定为可接受边界，
	// 不额外引入 openat/fd 执行等复杂机制（需要时再收紧）。
	// Windows 的 .bat/.cmd/.ps1 解释器按路径重开脚本，没有干净的 fd 执行法，故不改执行分支；
	// 残余边界即「能写 output/ 才能借此窗口替换」，与代码自认的写权限前提一致。
	if runtime.GOOS != "windows" {
		if st, statErr := os.Stat(realScript); statErr == nil {
			if st.Mode()&0o100 == 0 {
				if err := os.Chmod(realScript, st.Mode()|0o100); err != nil {
					slog.Warn(fmt.Sprintf("设置脚本执行权限失败: %v", err))
				}
			}
		}

		// 只读文件头 2 字节判断 shebang，避免把可能很大的脚本整份读入内存。
		if hasShebang, err := readShebangHeader(realScript); err == nil {
			if !hasShebang {
				slog.Warn("脚本缺少shebang行，请在脚本开头添加对应的：#!/bin/bash、#!/bin/sh、#!/usr/bin/env bash 等")
			}
		}
	}

	// 【安全修复 2026-11-30】所有分支一律执行 realScript（EvalSymlinks 解析后
	// 的**真实**路径），而不是 absScript / absPath / 原始配置串。
	//
	// 此前这里有个 TOCTOU 窗口：函数开头（:42-55）用 realScript 通过白名单校验，
	// 而执行用的是词法路径 absScript（filepath.Abs 只做字符串绝对化，不解析软链）。
	// 于是在「校验通过」与「exec 执行」之间，把 output/x.bat 换成一个指向
	// 任意程序的软链，exec 就会跑到白名单之外去。
	// 改为检查与执行同路径后，这个窗口自然消失。
	ctx, cancel := context.WithTimeout(context.Background(), CallbackTimeout)
	defer cancel()

	cmd := buildCallbackCmd(ctx, realScript)

	// 设置工作目录为脚本真实所在目录
	cmd.Dir = filepath.Dir(realScript)

	// 设置环境变量，传递成功节点数量
	cmd.Env = append(os.Environ(), fmt.Sprintf("SUCCESS_COUNT=%d", successCount))

	// 合并 stdout/stderr（等价于原 CombinedOutput），由 runWithProcessTree 负责进程树处置
	// 限容 writer 约 1MB 截断保留尾部+标记：无界 Buffer 会被脚本狂暴输出撑爆内存（PC-22）。
	output := &limitedBuffer{capBytes: 1 << 20}
	cmd.Stdout = output
	cmd.Stderr = output
	cmd.WaitDelay = callbackWaitDelay

	if err := runWithProcessTree(ctx, cmd); err != nil {
		slog.Error(fmt.Sprintf("执行回调脚本失败: %v, 输出: %s", err, output.String()))
		return fmt.Errorf("回调脚本执行失败: %w", err)
	}
	slog.Info("回调脚本执行成功")
	return nil
}

// hasWindowsCmdMeta 判断路径是否含 Windows 命令解释器元字符。
// 除 % ^ & | < > " 与换行外，cmd 还会把 ( ) 当命令分组、把 , ; = 当参数分隔符，
// 例如 "notify (1).bat" 会被解析成两条命令，因此一并拒绝。
// .bat/.cmd 之外的 .ps1 分支由 PowerShell 解析参数：! 触发延迟展开，
// $ 做变量展开，反引号是转义符，单引号是字符串定界符，同样一并拒绝。
func hasWindowsCmdMeta(path string) bool {
	return strings.ContainsAny(path, "%^&|<>\"(),;=!$`'\n\r")
}

// readShebangHeader 只读取脚本前 2 字节判断是否为 "#!"，不读取整份文件。
func readShebangHeader(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	var hdr [2]byte
	n, err := io.ReadFull(f, hdr[:])
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return false, err
	}
	if n == 0 {
		return false, nil
	}
	return n == 2 && hdr[0] == '#' && hdr[1] == '!', nil
}

// limitedBuffer 限容输出缓冲：超过帽后保留尾部并标记截断，防无界输出撑爆内存。
type limitedBuffer struct {
	capBytes  int
	buf       bytes.Buffer
	truncated bool
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if l.capBytes <= 0 {
		return n, nil
	}
	if len(p) >= l.capBytes {
		l.truncated = true
		l.buf.Reset()
		l.buf.Write(p[len(p)-l.capBytes:])
		return n, nil
	}
	l.buf.Write(p)
	if over := l.buf.Len() - l.capBytes; over > 0 {
		l.truncated = true
		var nb bytes.Buffer
		nb.Grow(l.capBytes)
		nb.Write(l.buf.Bytes()[over:])
		l.buf = nb
	}
	return n, nil
}

func (l *limitedBuffer) String() string {
	s := l.buf.String()
	if l.truncated {
		return "[output truncated]\n" + s
	}
	return s
}

// buildCallbackCmd 按操作系统与扩展名构造命令。
//
// 四个分支收敛到这里，是为了让「用 CommandContext」只有一处可漏：
// 原先四分支各自 exec.Command，加超时时很容易只改一半。
func buildCallbackCmd(ctx context.Context, script string) *exec.Cmd {
	if runtime.GOOS != "windows" {
		// Unix/Linux/MacOS 系统
		return exec.CommandContext(ctx, script)
	}

	// Windows 系统
	switch ext := strings.ToLower(filepath.Ext(script)); ext {
	case ".bat", ".cmd":
		return exec.CommandContext(ctx, "cmd", "/C", script)

	case ".ps1":
		// 使用 -ExecutionPolicy Bypass 绕过执行策略限制
		return exec.CommandContext(ctx, "powershell", "-ExecutionPolicy", "Bypass", "-File", script)

	default:
		return exec.CommandContext(ctx, script)
	}
}

// resolveCallbackOutputDir 返回回调脚本白名单的允许根，口径与
// save/method.NewLocalSaver 的产物目录完全一致：
// output-dir 显式值 > 非默认配置目录下的 <ConfigDir>/output > <exeDir>/output。
//
// utils 不能反向 import save/method（后者依赖 utils），所以按同一规则复刻。
// 改 save/method/local.go 的目录选择逻辑时必须同步这里，否则合法回调脚本
// 会被白名单拒绝（安全方向，但功能静默失效）。
func resolveCallbackOutputDir() string {
	defaultConfigDir := filepath.Join(GetPrivateStorageDir(), "config")
	switch {
	case config.GlobalConfig.OutputDir != "":
		return config.GlobalConfig.OutputDir
	case config.GlobalConfig.ConfigDir != "" && config.GlobalConfig.ConfigDir != defaultConfigDir:
		return filepath.Join(config.GlobalConfig.ConfigDir, "output")
	default:
		return filepath.Join(GetExternalStorageDir(), "output")
	}
}
