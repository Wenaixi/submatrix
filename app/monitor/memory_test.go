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

// TestCheckMemoryHonorsInjectedReadyWait app-core-4：
// 注入的就绪等待替身必须被生产路径真正使用。
//
// 修复前 checkMemory 直接调 waitNewProcessReadyFrom，而可替换的是
// waitNewProcessReady（零生产调用点）：替身形同虚设，真实等待跑满超时。
// 这里用「会存活 30s 的测试子进程」保证真实等待必然耗满超时，
// 再用耗时把「替身生效（立刻返回）」与「替身无效（等满 2s）」区分开。
func TestCheckMemoryHonorsInjectedReadyWait(t *testing.T) {
	oldCmd, oldWait := selfCommandFn, waitNewProcessReadyFrom
	oldTimeout, oldPoll := newProcessReadyTimeout, newProcessReadyPoll
	defer func() {
		selfCommandFn, waitNewProcessReadyFrom = oldCmd, oldWait
		newProcessReadyTimeout, newProcessReadyPoll = oldTimeout, oldPoll
	}()

	selfCommandFn = func() *exec.Cmd {
		cmd := exec.Command(os.Args[0], "-test.run=^TestReadyWaitHelperProcess$")
		cmd.Env = append(os.Environ(), "MONITOR_READY_WAIT_HELPER=1")
		return cmd
	}
	waitNewProcessReadyFrom = func(pid int, startedAt time.Time) bool { return false }
	newProcessReadyTimeout = 2 * time.Second
	newProcessReadyPoll = 10 * time.Millisecond

	start := time.Now()
	if checkMemory(1) {
		t.Fatal("新进程未就绪时应返回 false（继续轮询下轮重试）")
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("注入的就绪等待替身未被生产路径使用，实际等待了 %v（真实超时）", elapsed)
	}
}

// TestReadyWaitHelperProcess 是上一条用例的子进程：仅在被显式调度时长眠，
// 让父进程的真实等待必须耗满超时才结束。
func TestReadyWaitHelperProcess(t *testing.T) {
	if os.Getenv("MONITOR_READY_WAIT_HELPER") != "1" {
		return
	}
	time.Sleep(30 * time.Second)
}

// TestCheckMemoryDoesNotExitWhenNewProcessNotReady appcore-9 / 9-1/9-2：
// 新进程未在超时内就绪时旧进程不得退出（修复前 Start 成功即 os.Exit），
// 且不得返回 true 终止 30s 轮询（修复前 return true = 放弃且再不尝试）。
// 用替身：新进程命令真能 Start（空测试子进程），就绪等待被替换为「恒 false」，
// 断言 checkMemory 返回 false（继续轮询下轮重试）且进程未被杀——
// 能走到断言本身即证明没 os.Exit（退出会直接杀测试进程）。改回 return true 即红。
func TestCheckMemoryDoesNotExitWhenNewProcessNotReady(t *testing.T) {
	oldCmd, oldWait := selfCommandFn, waitNewProcessReadyFrom
	oldTimeout, oldPoll := newProcessReadyTimeout, newProcessReadyPoll
	defer func() {
		selfCommandFn, waitNewProcessReadyFrom = oldCmd, oldWait
		newProcessReadyTimeout, newProcessReadyPoll = oldTimeout, oldPoll
	}()

	// 起一个真子进程：优先用测试二进制自身（go test 进程不可直接当命令），
	// 改用系统 sleep——Windows 无 sleep，故用本测试进程的可执行文件起
	// 一个「跑 -test.run 不存在用例即刻退出」的短命子命令不合适；
	// 稳妥做法：命令可 Start 但 waitNewProcessReadyFrom 恒 false，checkMemory
	// 必须在等待逻辑里放弃退出（直接 return true）。子进程用
	// exec.Command(os.Args[0], "-test.run=^$") 起一个空测试二进制进程，
	// 它会立刻退出并快速被回收，不影响断言的「不退」结论。
	selfCommandFn = func() *exec.Cmd {
		return exec.Command(os.Args[0], "-test.run=^$")
	}
	waitNewProcessReadyFrom = func(pid int, startedAt time.Time) bool { return false }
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
