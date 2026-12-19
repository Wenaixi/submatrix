package app

// 第 6 轮核心进程回归：配置保存的 mtime 口径、监听地址裸主机、SetPorts 主机保留。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/config"
)

// TestR6ApplyConfigAfterSaveWhileCheckingKeepsMtime 锁定：
// 检测进行中保存配置只能置 pendingReload，绝不能消费 mtime。
//
// pendingReload 的唯一消费者是检测收尾的 applyPendingReload；若保存发生在
// 它之后，或它抢 reloading 失败，则 mtime 一旦被推进，3s 轮询见「无新变化」
// 不再重试，配置要等到下一轮检测才生效（最坏一个检测间隔）。
// 修复前第二条断言失败：checking 分支 advanceTo=loadMod 在 defer 里推进
// lastConfigMod。
func TestR6ApplyConfigAfterSaveWhileCheckingKeepsMtime(t *testing.T) {
	restoreGlobalConfig(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	base := "api-key: k\nsubscription-key: sub-1234567890abcd\nlisten-port: \"8199\"\n"
	if err := os.WriteFile(path, []byte(base+"min-speed: 1111\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	app := New("", "", path)
	if err := app.InitConfigLoad(); err != nil {
		t.Fatal(err)
	}
	// 对齐 interval，避免 onConfigChange 因调度变化重建定时器。
	app.timerMu.Lock()
	app.interval = clampCheckInterval(config.GlobalConfig.CheckInterval)
	app.timerMu.Unlock()
	app.configModMu.Lock()
	app.lastConfigMod = time.Time{}
	app.configModMu.Unlock()

	app.checking.Store(true)
	if err := os.WriteFile(path, []byte(base+"min-speed: 2222\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	pending, err := app.ApplyConfigAfterSave()
	if err != nil || !pending {
		t.Fatalf("检测进行中保存应 pending 且无错误，got pending=%v err=%v", pending, err)
	}
	app.configModMu.Lock()
	got := app.lastConfigMod
	app.configModMu.Unlock()
	if !got.IsZero() {
		t.Fatalf("checking 分支消费了 mtime（lastConfigMod=%v），轮询将不再重试", got)
	}

	app.checking.Store(false)
	if ok := app.tryReloadByModTime(); !ok {
		t.Fatal("检测结束后轮询必须能重载这次保存")
	}
	if config.GlobalConfig.MinSpeed != 2222 {
		t.Fatalf("保存内容未生效：min-speed=%d, want 2222", config.GlobalConfig.MinSpeed)
	}
}

// TestR6NormalizeListenAddrBareHost 锁定裸主机不得丢主机：
// 127.0.0.1 / localhost / ::1 / [::1] 此前 SplitHostPort 全部失败，
// 直接回落 ":8199"（0.0.0.0），把「只监听回环」变成内网可达。
func TestR6NormalizeListenAddrBareHost(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"127.0.0.1", "127.0.0.1:8199"},
		{"localhost", "localhost:8199"},
		{"::1", "[::1]:8199"},
		{"[::1]", "[::1]:8199"},
	} {
		if got := normalizeListenAddr(tc.in); got != tc.want {
			t.Errorf("normalizeListenAddr(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// TestR6SetPortsKeepsListenHost 锁定：
// 磁盘上 listen-port 带 IP 前缀时，SetPorts 后内存值也必须保留同一主机。
// 修复前内存被写成裸端口，normalizeListenAddr 补成 ":18080"（全网卡），
// 同进程的端口探测与重绑与磁盘配置不一致。
func TestR6SetPortsKeepsListenHost(t *testing.T) {
	restoreGlobalConfig(t)
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfgPath, []byte("listen-port: '127.0.0.1:8199'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	config.GlobalConfig = &config.Config{ListenPort: "127.0.0.1:8199"}
	app := New("", "", cfgPath)

	if err := app.SetPorts("18080", ""); err != nil {
		t.Fatalf("SetPorts 不应失败: %v", err)
	}
	if got := config.GlobalConfig.ListenPort; got != "127.0.0.1:18080" {
		t.Fatalf("内存 ListenPort 丢了主机前缀：got %q, want %q", got, "127.0.0.1:18080")
	}
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "127.0.0.1:18080") {
		t.Fatalf("磁盘应保留 IP 前缀，实际 %q", string(raw))
	}
}
