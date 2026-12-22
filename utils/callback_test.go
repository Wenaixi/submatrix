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

	origCfg := config.Current().Clone()
	t.Cleanup(func() { config.Store(origCfg) })
	config.Mutate(func(c *config.Config) { c.OutputDir = filepath.Join(dir, "output") })
	config.Mutate(func(c *config.Config) { c.CallbackScript = script })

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

func TestCallbackReadShebangHeader(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name string
		body string
		want bool
	}{
		{"标准 shebang", "#!/bin/sh\necho hi\n", true},
		{"env shebang", "#!/usr/bin/env bash\n", true},
		{"无 shebang", "echo hi\n", false},
		{"单字节", "#", false},
		{"空文件", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(dir, strings.ReplaceAll(tc.name, "/", "_"))
			if err := os.WriteFile(p, []byte(tc.body), 0o644); err != nil {
				t.Fatal(err)
			}
			got, err := readShebangHeader(p)
			if err != nil {
				t.Fatalf("readShebangHeader 出错: %v", err)
			}
			if got != tc.want {
				t.Errorf("got=%v want=%v", got, tc.want)
			}
		})
	}
}

func TestCallbackHasWindowsCmdMeta(t *testing.T) {
	for _, ch := range []string{"%", "^", "&", "|", "<", ">", "\"", "(", ")", ",", ";", "=", "!", "$", "`", "'", "\n", "\r"} {
		if !hasWindowsCmdMeta(`C:\output\a` + ch + `b.cmd`) {
			t.Errorf("元字符 %q 应被识别", ch)
		}
	}
	for _, p := range []string{`C:\output\script.cmd`, `C:\output\my script.sh`, `output/ok.sh`} {
		if hasWindowsCmdMeta(p) {
			t.Errorf("正常路径不应被拒绝: %q", p)
		}
	}
}

func TestCallbackWindowsPathWithCmdMetaRejected(t *testing.T) {
	// 把路径解释口径切到 windows，使该分支在 Linux/macOS 上同样被覆盖：
	// 只测 hasWindowsCmdMeta 纯谓词时，删掉 ExecuteCallback 里的调用点仍会绿。
	origGOOS := callbackGOOS
	callbackGOOS = "windows"
	t.Cleanup(func() { callbackGOOS = origGOOS })

	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.MkdirAll("output", 0o755); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join("output", "evil&name.cmd")
	if err := os.WriteFile(script, []byte("@echo off\r\necho hi\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	orig := config.Current().Clone()
	t.Cleanup(func() { config.Store(orig) })
	config.Mutate(func(c *config.Config) { c.OutputDir = filepath.Join(dir, "output") })
	config.Mutate(func(c *config.Config) { c.CallbackScript = script })
	err := ExecuteCallback(1)
	if err == nil || !strings.Contains(err.Error(), "元字符") {
		t.Fatalf("含 cmd 元字符的路径应被拒绝，实际 err=%v", err)
	}
}

// 白名单根必须跟随真实产物目录，而不是进程启动目录。
func TestResolveCallbackOutputDir(t *testing.T) {
	orig := config.Current().Clone()
	t.Cleanup(func() { config.Store(orig) })

	config.Mutate(func(c *config.Config) { c.OutputDir = "" })
	config.Mutate(func(c *config.Config) { c.ConfigDir = filepath.Join(GetPrivateStorageDir(), "config") })
	if got, want := resolveCallbackOutputDir(), filepath.Join(GetExternalStorageDir(), "output"); got != want {
		t.Errorf("默认布局应取程序目录下的 output，got %q want %q", got, want)
	}

	customCfgDir := filepath.Join("D:", "custom", "config")
	config.Mutate(func(c *config.Config) { c.ConfigDir = customCfgDir })
	if got, want := resolveCallbackOutputDir(), filepath.Join(customCfgDir, "output"); got != want {
		t.Errorf("-f 指向别处应跟随配置目录，got %q want %q", got, want)
	}

	config.Mutate(func(c *config.Config) { c.OutputDir = filepath.Join("D:", "explicit-output") })
	if got, want := resolveCallbackOutputDir(), config.Current().OutputDir; got != want {
		t.Errorf("显式 output-dir 应最高优先，got %q want %q", got, want)
	}
}
