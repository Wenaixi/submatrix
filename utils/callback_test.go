package utils

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/config"
)

// 对应 glue-04：回调脚本挂起时 ExecuteCallback 必须被超时掐断，
// 而不是把整轮检测收尾拖死。
func TestCallbackScriptIsKilledOnTimeout(t *testing.T) {
	// 不用 t.TempDir：被杀的孙进程可能还持有目录句柄数毫秒，
	// TempDir 的严格清理会因此把「逻辑通过」报成失败。
	dir, err := os.MkdirTemp("", "submatrix-callback")
	if err != nil {
		t.Fatalf("创建临时目录失败: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	t.Chdir(dir)

	if err := os.MkdirAll("output", 0o755); err != nil {
		t.Fatalf("创建 output 目录失败: %v", err)
	}

	var script, body string
	if runtime.GOOS == "windows" {
		script = filepath.Join("output", "hang.cmd")
		// ping 既不读标准输入，也会稳定挂住约 30 秒
		body = "@echo off\r\nping -n 31 127.0.0.1 > nul\r\n"
	} else {
		script = filepath.Join("output", "hang.sh")
		body = "#!/bin/sh\nsleep 30\n"
	}
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatalf("写入测试脚本失败: %v", err)
	}

	origCfg := *config.GlobalConfig
	t.Cleanup(func() { *config.GlobalConfig = origCfg })
	config.GlobalConfig.CallbackScript = script

	origTimeout := CallbackTimeout
	CallbackTimeout = 300 * time.Millisecond
	t.Cleanup(func() { CallbackTimeout = origTimeout })

	start := time.Now()
	err = ExecuteCallback(1)
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("脚本挂起时必须返回超时错误，否则检测收尾会永久阻塞")
	}
	if elapsed > 10*time.Second {
		t.Fatalf("回调脚本挂起未被掐断，耗时 %v", elapsed)
	}
}
