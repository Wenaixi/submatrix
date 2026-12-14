package utils

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/config"
)

// TestLimitedBufferTruncation 回归 PC-22：限容 writer 超帽必须截断留尾+标记，
// 未超原样，Write 必须返回写入字节数 n（否则 io 层会误判短写）。
func TestLimitedBufferTruncation(t *testing.T) {
	const cap = 64
	lb := &limitedBuffer{capBytes: cap}
	n, err := lb.Write([]byte("hello"))
	if err != nil || n != 5 {
		t.Fatalf("小写入应返回 (5, nil)，实际 (%d, %v)", n, err)
	}
	if got := lb.String(); got != "hello" {
		t.Fatalf("未超帽应原样，实际 %q", got)
	}

	over := bytes.Repeat([]byte("a"), 200)
	n, err = lb.Write(over)
	if err != nil || n != len(over) {
		t.Fatalf("超帽写入应返回 (%d, nil)，实际 (%d, %v)", len(over), n, err)
	}
	s := lb.String()
	if !strings.HasPrefix(s, "[output truncated]\n") {
		t.Fatalf("超帽应带截断标记，实际前缀 %q", s[:min(40, len(s))])
	}
	if !strings.Contains(s, "aaaa") {
		t.Fatal("截断后应保留尾部内容")
	}
	if len(s) > cap+40 {
		t.Fatalf("截断后长度应受帽约束（±标记），实际 %d", len(s))
	}

	// 1MiB 级别真实帽：写入 2MiB 应被截到帽内且留尾
	big := &limitedBuffer{capBytes: 1 << 20}
	tail := []byte("TAILMARKER")
	payload := append(bytes.Repeat([]byte("b"), 2<<20-len(tail)), tail...)
	if n, err := big.Write(payload); err != nil || n != len(payload) {
		t.Fatalf("大写入应返回 (%d, nil)，实际 (%d, %v)", len(payload), n, err)
	}
	bs := big.String()
	if !strings.HasSuffix(bs, "TAILMARKER") {
		t.Fatal("大写入截断后应保留尾部标记")
	}
	if !strings.HasPrefix(bs, "[output truncated]\n") {
		t.Fatal("大写入应带截断标记")
	}
}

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
