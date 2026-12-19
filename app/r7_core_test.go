package app

// R7 core 批次回归（2026-12-19）：
//  1. 等空闲超时必须回滚 lastConfigMod，并保留 pendingReload；
//  2. checking 的 CAS 与 shuttingDown 复查之间被 Shutdown 插入时必须回滚；
//  3. 监听地址展示不得把 host 拼进 localhost。

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/check"
)

// TestR7ReloadIdleTimeoutKeepsMtime r7-1：检测进行中且等空闲超时时，
// lastConfigMod 必须回滚到调用前的值，pendingReload 保持为真。
// 不回滚时 mtime 已被消费，本轮若 panic 跳过 applyPendingReload，
// 轮询因「无前进」不再重试，配置变更无限期不生效。
func TestR7ReloadIdleTimeoutKeepsMtime(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("api-key: k\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	app := New("", "", path)
	prev := time.Unix(1000, 0)
	app.configModMu.Lock()
	app.lastConfigMod = prev
	app.configModMu.Unlock()
	app.checking.Store(true)
	app.cancel() // 让 waitForIdle 因 ctx 取消立即返回 false，不真等 10 秒

	if ok := app.reloadByModTime(false); ok {
		t.Fatal("检测进行中不得报告重载完成")
	}
	app.configModMu.Lock()
	got := app.lastConfigMod
	app.configModMu.Unlock()
	if !got.Equal(prev) {
		t.Errorf("等空闲超时后 lastConfigMod 必须回滚到 %v，got %v（否则轮询不再重试）", prev, got)
	}
	if !app.pendingReload.Load() {
		t.Error("等空闲超时后必须保留 pendingReload")
	}
}

// TestR7ClaimCheckingRollsBackOnShutdown r7-2：
// CAS 成功之后、复查之前 Shutdown 置位时，claimGroupCheck 必须回滚 checking
// 并返回明确错误（不是「已有检测」的 nil），调用方据此不会进入 checkProxies。
func TestR7ClaimCheckingRollsBackOnShutdown(t *testing.T) {
	app := New("", "", "")
	old := checkingCASForTest
	checkingCASForTest = func() { app.shuttingDown.Store(true) }
	t.Cleanup(func() { checkingCASForTest = old })

	started, err := app.claimGroupCheck("g")
	if started {
		t.Fatal("关闭窗口内不得报告已启动")
	}
	if !errors.Is(err, errAppShuttingDown) {
		t.Fatalf("关闭窗口内必须返回 errAppShuttingDown，got %v", err)
	}
	if app.checking.Load() {
		t.Fatal("拒绝后必须回滚 checking，否则关闭流程中的检测锁永远不释放")
	}
}

// TestR7TriggerCheckSkipsCheckProxiesAfterShutdown r7-2 续：
// triggerCheck 在 CAS 后才发现关闭时也必须直接返回。用 CurrentStepName
// 的哨兵值证明「未进入 checkProxies」：checkProxies 的任何路径
// （正常、出错、panic 恢复）都会改写它。
func TestR7TriggerCheckSkipsCheckProxiesAfterShutdown(t *testing.T) {
	app := New("", "", "")
	old := checkingCASForTest
	checkingCASForTest = func() { app.shuttingDown.Store(true) }
	t.Cleanup(func() { checkingCASForTest = old })

	oldStep, _ := check.CurrentStepName.Load().(string)
	t.Cleanup(func() { check.CurrentStepName.Store(oldStep) })
	const sentinel = "r7-sentinel"
	check.CurrentStepName.Store(sentinel)

	app.triggerCheck()

	if app.checking.Load() {
		t.Fatal("关闭窗口内 triggerCheck 必须回滚 checking")
	}
	if got, _ := check.CurrentStepName.Load().(string); got != sentinel {
		t.Fatalf("不得进入 checkProxies，CurrentStepName 被改写为 %q", got)
	}
}

// TestR7DisplayHostPort r7-4：带主机的监听地址不能拼出
// http://localhost:127.0.0.1:8199/admin；通配地址才展示 localhost。
func TestR7DisplayHostPort(t *testing.T) {
	cases := []struct {
		in   string
		host string
		port string
	}{
		{":8199", "localhost", "8199"},
		{"8199", "localhost", "8199"},
		{"127.0.0.1:8199", "127.0.0.1", "8199"},
		{"0.0.0.0:8199", "localhost", "8199"},
		{"[::]:8199", "localhost", "8199"},
	}
	for _, tc := range cases {
		host, port := displayHostPort(tc.in)
		if host != tc.host || port != tc.port {
			t.Errorf("displayHostPort(%q) = (%q, %q), want (%q, %q)", tc.in, host, port, tc.host, tc.port)
		}
	}
}
