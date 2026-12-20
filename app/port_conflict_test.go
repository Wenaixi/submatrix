package app

// 本文件锁定 AC-1：内存超限自重启在 CLI 模式下永远交接不成功。
//
// 缺陷链路：交接子进程启动后，端口预探发现旧进程仍占着端口，
// CLI 模式直接返回致命错误 -> main.go 退出 -> 就绪文件永远写不出来 ->
// 旧进程等待超时、杀掉子进程，30 秒后再试一次，永远循环。
//
// 判据：只有「重启交接环境」下端口占用才视为「旧进程尚在」而继续；
// 普通启动与 GUI 模式的既有语义都不得被放宽。

import (
	"os"
	"strings"
	"testing"
)

// clearRunModeEnv 清掉三个与启动模式相关的环境变量，保证用例互不串味。
func clearRunModeEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{"START_FROM_GUI", "SUB_CHECK_MEM_RESTARTED"} {
		old, ok := os.LookupEnv(k)
		if err := os.Unsetenv(k); err != nil {
			t.Fatalf("清理 %s 失败: %v", k, err)
		}
		key := k
		t.Cleanup(func() {
			if ok {
				_ = os.Setenv(key, old)
			} else {
				_ = os.Unsetenv(key)
			}
		})
	}
}

// TestPortConflictRestartHandoverContinues 是本次修复的核心回归：
// 内存重启交接子进程遇端口占用必须继续启动，交给 server.go 的绑定重试窗口。
func TestPortConflictRestartHandoverContinues(t *testing.T) {
	clearRunModeEnv(t)
	if err := os.Setenv("SUB_CHECK_MEM_RESTARTED", "1"); err != nil {
		t.Fatal(err)
	}

	if err := resolvePortConflict(":8199", false); err != nil {
		t.Fatalf("内存重启交接子进程遇端口占用应继续启动（旧进程尚在），实际致命: %v", err)
	}
}

// TestPortConflictNormalStartupStillFatal 对照：非重启环境端口占用仍致命。
func TestPortConflictNormalStartupStillFatal(t *testing.T) {
	clearRunModeEnv(t)

	err := resolvePortConflict(":8199", false)
	if err == nil {
		t.Fatal("普通 CLI 启动遇端口占用必须返回致命错误")
	}
	if !strings.Contains(err.Error(), "已被占用") {
		t.Fatalf("错误信息应说明端口被占用，实际: %v", err)
	}
}

// TestPortConflictGUIModeStillWarnsOnly 对照：GUI 模式既有语义不变（只告警）。
func TestPortConflictGUIModeStillWarnsOnly(t *testing.T) {
	clearRunModeEnv(t)
	if err := os.Setenv("START_FROM_GUI", "1"); err != nil {
		t.Fatal(err)
	}

	if err := resolvePortConflict(":8199", false); err != nil {
		t.Fatalf("GUI 模式端口占用应只告警，实际: %v", err)
	}
}

// TestPortConflictFreePortPasses 端口空闲时任何模式都放行。
func TestPortConflictFreePortPasses(t *testing.T) {
	clearRunModeEnv(t)
	if err := os.Setenv("SUB_CHECK_MEM_RESTARTED", "1"); err != nil {
		t.Fatal(err)
	}

	if err := resolvePortConflict(":8199", true); err != nil {
		t.Fatalf("端口空闲应放行，实际: %v", err)
	}
}
