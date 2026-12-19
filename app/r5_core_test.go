package app

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// R5-1：端口必须是合法 TCP 端口（1-65535）。
//
// 0 / 65536 / 70000 在运行期会被 normalizeListenAddr 静默回落 8199，
// 若 SetPorts 放行就会写内存又写盘，用户以为已换端口。这里要求入口即拒，
// 且内存与磁盘都保持原样；8199 则必须成功落盘。
func TestR5SetPortsRejectsOutOfRangePort(t *testing.T) {
	restoreGlobalConfig(t)
	config.GlobalConfig = &config.Config{ListenPort: ":18199", SubStorePort: ":18299"}

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	orig := "listen-port: ':18199'\nsub-store-port: ':18299'\n"
	if err := os.WriteFile(cfgPath, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}
	app := New("", "", cfgPath)

	for _, bad := range []string{"0", "65536", "70000"} {
		err := app.SetPorts(bad, "")
		if err == nil {
			t.Fatalf("SetPorts(%q) 应报错（超出 1-65535），实际 nil", bad)
		}
		if !strings.Contains(err.Error(), "1-65535") {
			t.Fatalf("SetPorts(%q) 错误应说明范围，实际 %v", bad, err)
		}
		if config.GlobalConfig.ListenPort != ":18199" || config.GlobalConfig.SubStorePort != ":18299" {
			t.Fatalf("SetPorts(%q) 不得改内存：listen=%q sub=%q", bad,
				config.GlobalConfig.ListenPort, config.GlobalConfig.SubStorePort)
		}
		raw, rerr := os.ReadFile(cfgPath)
		if rerr != nil {
			t.Fatal(rerr)
		}
		if string(raw) != orig {
			t.Fatalf("SetPorts(%q) 不得写盘：实际 %q", bad, string(raw))
		}
	}

	if err := app.SetPorts("8199", ""); err != nil {
		t.Fatalf("合法端口 8199 应成功: %v", err)
	}
	if config.GlobalConfig.ListenPort != "8199" {
		t.Fatalf("成功后内存 listen-port 应为 8199，实际 %q", config.GlobalConfig.ListenPort)
	}
	if config.GlobalConfig.SubStorePort != ":18299" {
		t.Fatalf("空 sub-store 不得改内存，实际 %q", config.GlobalConfig.SubStorePort)
	}
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := readTopLevelPortValue(string(raw), "listen-port"); got != "8199" {
		t.Fatalf("落盘后 listen-port 应为 8199，实际 %q", got)
	}
	if got := readTopLevelPortValue(string(raw), "sub-store-port"); got != "18299" {
		t.Fatalf("未指定的 sub-store-port 应保持 18299，实际 %q", got)
	}
}

// R5-2：host:port 里端口缺失或越界时，必须保留 host 只回落端口。
//
// 原先直接 return DefaultPort，丢弃 127.0.0.1 / ::1，最终绑 0.0.0.0:8199，
// 把「只监听回环」变成内网可达。
func TestR5NormalizeListenAddrKeepsHost(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"127.0.0.1:", "127.0.0.1:8199"},
		{"[::1]:70000", "[::1]:8199"},
		{":8199", ":8199"},
		{":", ":8199"},
		{"127.0.0.1:0", "127.0.0.1:8199"},
		{"127.0.0.1:abc", "127.0.0.1:8199"},
		{"127.0.0.1:18080", "127.0.0.1:18080"},
		{"8199", ":8199"},
		{"", ":8199"},
	} {
		if got := normalizeListenAddr(tc.in); got != tc.want {
			t.Errorf("normalizeListenAddr(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// R5-3：停机收尾窗口内 triggerCheck 必须直接返回，不得抢占 checking。
//
// 与 claimGroupCheck 的 shuttingDown 守卫同一口径。没有守卫时 CAS 仍会成功，
// checkProxies 照常启动（日志「启动检测任务」），并与 Run 的 defer 清理并发。
func TestR5TriggerCheckRefusesAfterShutdown(t *testing.T) {
	restoreGlobalConfig(t)
	config.GlobalConfig = &config.Config{}

	// 捕获 slog，用于证明 checkProxies 根本没被进入：
	// 只断言 checking/lastCheck 的话，若 checkProxies 中途 panic，
	// 恢复路径同样会把两者复位，测试会假绿。
	prev := slog.Default()
	var buf bytes.Buffer
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	app := New("", "", filepath.Join(t.TempDir(), "config.yaml"))
	app.shuttingDown.Store(true)
	app.triggerCheck()

	if app.checking.Load() {
		t.Fatal("停机后 triggerCheck 不得占用 checking")
	}
	if v := app.lastCheck.time.Load(); v != nil {
		t.Fatalf("停机后不得写入 lastCheck.time，实际 %v", v)
	}
	if app.lastCheck.duration.Load() != 0 {
		t.Fatalf("停机后不得写入 lastCheck.duration，实际 %d", app.lastCheck.duration.Load())
	}
	if out := buf.String(); strings.Contains(out, "启动检测任务") {
		t.Fatalf("停机后不得进入 checkProxies，日志: %s", out)
	}
}
