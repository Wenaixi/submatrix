package monitor

// 本文件锁定 app-core-03：内存超限时「重启失败不得退出进程」。
//
// 修复前 getSelfCommand 返回 nil（os.Executable 失败）与 cmd.Start() 失败
// 两条分支都只打日志、不 return，直接落到 os.Exit(1)：没有任何进程在跑，
// 裸机/桌面部署就此消失。两条用例若回退，测试进程会被 os.Exit(1) 直接杀掉，
// 表现为包级 FAIL 而不是某个断言失败 —— 这本身就是最强的红灯。

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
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

// TestCheckMemoryDoesNotExitWhenNewProcessNotReady appcore-9 / 9-1/9-2：
// 新进程未在超时内就绪时旧进程不得退出（修复前 Start 成功即 os.Exit），
// 且不得返回 true 终止 30s 轮询（修复前 return true = 放弃且再不尝试）。
// 用替身：新进程命令真能 Start（空测试子进程），就绪等待被替换为「恒 false」，
// 断言 checkMemory 返回 false（继续轮询下轮重试）且进程未被杀——
// 能走到断言本身即证明没 os.Exit（退出会直接杀测试进程）。改回 return true 即红。
func TestCheckMemoryDoesNotExitWhenNewProcessNotReady(t *testing.T) {
	oldCmd, oldWait := selfCommandFn, waitNewProcessReady
	oldTimeout, oldPoll := newProcessReadyTimeout, newProcessReadyPoll
	defer func() {
		selfCommandFn, waitNewProcessReady = oldCmd, oldWait
		newProcessReadyTimeout, newProcessReadyPoll = oldTimeout, oldPoll
	}()

	// 起一个真子进程：优先用测试二进制自身（go test 进程不可直接当命令），
	// 改用系统 sleep——Windows 无 sleep，故用本测试进程的可执行文件起
	// 一个「跑 -test.run 不存在用例即刻退出」的短命子命令不合适；
	// 稳妥做法：命令可 Start 但 waitNewProcessReady 恒 false，checkMemory
	// 必须在等待逻辑里放弃退出（直接 return true）。子进程用
	// exec.Command(os.Args[0], "-test.run=^$") 起一个空测试二进制进程，
	// 它会立刻退出并快速被回收，不影响断言的「不退」结论。
	selfCommandFn = func() *exec.Cmd {
		return exec.Command(os.Args[0], "-test.run=^$")
	}
	waitNewProcessReady = func(pid int) bool { return false }
	newProcessReadyTimeout = 100 * time.Millisecond
	newProcessReadyPoll = 10 * time.Millisecond

	if checkMemory(1) {
		t.Fatal("新进程未就绪时应返回 false（继续轮询下轮重试），不得终止轮询，不得退出")
	}
	// 能走到这里即证明未 os.Exit（r8appcore-2 已删 tcpPortOpen 自探判据，
	// 端口连通不再作就绪信号，此处仅保留监听对照证明替身不依赖真服务）。
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("起测试监听失败: %v", err)
	}
	_ = ln.Addr().String()
	_ = ln.Close()
}
