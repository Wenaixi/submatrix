package monitor

// 本文件锁定 app-core-03：内存超限时「重启失败不得退出进程」。
//
// 修复前 getSelfCommand 返回 nil（os.Executable 失败）与 cmd.Start() 失败
// 两条分支都只打日志、不 return，直接落到 os.Exit(1)：没有任何进程在跑，
// 裸机/桌面部署就此消失。两条用例若回退，测试进程会被 os.Exit(1) 直接杀掉，
// 表现为包级 FAIL 而不是某个断言失败 —— 这本身就是最强的红灯。

import (
	"os/exec"
	"path/filepath"
	"testing"
)

// TestCheckMemoryDoesNotExitWhenRestartUnavailable 拿不到重启命令时只放弃、不退出。
func TestCheckMemoryDoesNotExitWhenRestartUnavailable(t *testing.T) {
	old := selfCommandFn
	defer func() { selfCommandFn = old }()

	selfCommandFn = func() *exec.Cmd { return nil }

	if !checkMemory(1) {
		t.Fatal("无法构造重启命令时应返回 true（已放弃），由调用方停止轮询")
	}
}

// TestCheckMemoryDoesNotExitWhenStartFails 新进程启动失败时只放弃、不退出。
func TestCheckMemoryDoesNotExitWhenStartFails(t *testing.T) {
	old := selfCommandFn
	defer func() { selfCommandFn = old }()

	missing := filepath.Join(t.TempDir(), "does-not-exist.exe")
	selfCommandFn = func() *exec.Cmd { return exec.Command(missing) }

	if !checkMemory(1) {
		t.Fatal("新进程启动失败时应返回 true（已放弃），不得退出进程")
	}
}

// TestCheckMemoryReturnsFalseBelowLimit 未超限时不得报告「已处理」。
func TestCheckMemoryReturnsFalseBelowLimit(t *testing.T) {
	if checkMemory(^uint64(0)) {
		t.Fatal("内存未超限时 checkMemory 应返回 false，让轮询继续")
	}
}
