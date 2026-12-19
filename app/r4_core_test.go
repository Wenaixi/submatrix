package app

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// D2：禁用组触发检测必须 409，且不得启动检测、不得泄漏 checking。
// 旧实现只查组存在：claim 成功后 checkProxies 跳过禁用组，仍回 200「已触发」。
func TestTriggerGroupCheckDisabledGroup(t *testing.T) {
	old := config.GlobalConfig
	config.GlobalConfig = &config.Config{Groups: []config.GroupConfig{
		{Name: "on-g", Enabled: boolPtr(true)},
		{Name: "off-g", Enabled: boolPtr(false)},
	}}
	t.Cleanup(func() { config.GlobalConfig = old })

	oldRun := groupCheckRunForTest
	var runs atomic.Int32
	groupCheckRunForTest = func(app *App, name string) error {
		runs.Add(1)
		return nil
	}
	t.Cleanup(func() { groupCheckRunForTest = oldRun })

	app := &App{}
	r := groupCheckRouter(app)

	req := httptest.NewRequest(http.MethodPost, "/api/groups/off-g/check", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusConflict {
		t.Fatalf("禁用组应 409，得到 %d body=%s", w.Code, w.Body.String())
	}
	if app.checking.Load() {
		t.Fatal("禁用组被拒后 checking 必须为 false，不得泄漏")
	}
	if got := runs.Load(); got != 0 {
		t.Fatalf("禁用组不得启动检测，实际启动 %d 次", got)
	}
}

// D3：带主机、多冒号、内嵌空格的端口必须在写盘前被拒绝；
// 空端口沿用既有拒绝；裸数字端口仍成功并落盘。
func TestSetPortsRejectsNonNumericPort(t *testing.T) {
	restoreGlobalConfig(t)
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	orig := "listen-port: ':8199'\nsub-store-port: ':8299'\n"
	if err := os.WriteFile(cfgPath, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}
	origListen, origSub := config.GlobalConfig.ListenPort, config.GlobalConfig.SubStorePort
	t.Cleanup(func() {
		config.GlobalConfig.ListenPort, config.GlobalConfig.SubStorePort = origListen, origSub
	})
	config.GlobalConfig.ListenPort, config.GlobalConfig.SubStorePort = ":8199", ":8299"
	app := New("", "", cfgPath)

	for _, tc := range []struct{ httpPort, subPort, wantMsg string }{
		{"127.0.0.1:18080", "18299", "端口只接受数字端口号"},
		{"[::1]:18080", "18299", "端口只接受数字端口号"},
		{"180:80", "18299", "端口只接受数字端口号"},
		{"180 80", "18299", "端口只接受数字端口号"},
		{"18080", "127.0.0.1:18299", "端口只接受数字端口号"},
	} {
		err := app.SetPorts(tc.httpPort, tc.subPort)
		if err == nil {
			t.Fatalf("SetPorts(%q,%q) 应返回 error，实际 nil", tc.httpPort, tc.subPort)
		}
		if !strings.Contains(err.Error(), tc.wantMsg) {
			t.Fatalf("SetPorts(%q,%q) 错误应含 %q，实际 %v", tc.httpPort, tc.subPort, tc.wantMsg, err)
		}
		if config.GlobalConfig.ListenPort != ":8199" || config.GlobalConfig.SubStorePort != ":8299" {
			t.Fatalf("SetPorts(%q,%q) 不得改内存：listen=%q sub=%q", tc.httpPort, tc.subPort,
				config.GlobalConfig.ListenPort, config.GlobalConfig.SubStorePort)
		}
		raw, rerr := os.ReadFile(cfgPath)
		if rerr != nil {
			t.Fatal(rerr)
		}
		if string(raw) != orig {
			t.Fatalf("SetPorts(%q,%q) 不得写盘：实际 %q", tc.httpPort, tc.subPort, string(raw))
		}
	}

	if err := app.SetPorts("18080", "18299"); err != nil {
		t.Fatalf("纯数字端口应成功: %v", err)
	}
	if config.GlobalConfig.ListenPort != "18080" || config.GlobalConfig.SubStorePort != "18299" {
		t.Fatalf("成功后内存端口应为新值，实际 listen=%q sub=%q",
			config.GlobalConfig.ListenPort, config.GlobalConfig.SubStorePort)
	}
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := readTopLevelPortValue(string(raw), "listen-port"); got != "18080" {
		t.Fatalf("落盘后 listen-port 应为 18080，实际 %q", got)
	}
	if got := readTopLevelPortValue(string(raw), "sub-store-port"); got != "18299" {
		t.Fatalf("落盘后 sub-store-port 应为 18299，实际 %q", got)
	}
}

// 追加项：sub-store-port 已随 Sub-Store 移除而无运行时行为，空值必须被忽略。
// SetPorts("18080","") 成功、仅 listen-port 变化，废弃键既不追加也不改写。
func TestSetPortsEmptySubStoreOnlyPersistsListenPort(t *testing.T) {
	restoreGlobalConfig(t)
	origListen, origSub := config.GlobalConfig.ListenPort, config.GlobalConfig.SubStorePort
	t.Cleanup(func() {
		config.GlobalConfig.ListenPort, config.GlobalConfig.SubStorePort = origListen, origSub
	})

	for _, tc := range []struct {
		name    string
		initial string
		wantSub string // 文件里已有的废弃键值；空表示键必须不存在
	}{
		{"已有废弃键不改写", "listen-port: ':8199'\nsub-store-port: ':8299'\n", "8299"},
		{"缺废弃键不追加", "listen-port: ':8199'\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			cfgPath := filepath.Join(dir, "config.yaml")
			if err := os.WriteFile(cfgPath, []byte(tc.initial), 0o600); err != nil {
				t.Fatal(err)
			}
			config.GlobalConfig.ListenPort, config.GlobalConfig.SubStorePort = ":8199", ":8299"
			app := New("", "", cfgPath)

			if err := app.SetPorts("18080", ""); err != nil {
				t.Fatalf("空 sub-store 端口不应报错: %v", err)
			}
			if config.GlobalConfig.ListenPort != "18080" {
				t.Fatalf("listen-port 内存应为 18080，实际 %q", config.GlobalConfig.ListenPort)
			}
			if config.GlobalConfig.SubStorePort != ":8299" {
				t.Fatalf("空 sub-store 不得改内存，实际 %q", config.GlobalConfig.SubStorePort)
			}
			raw, err := os.ReadFile(cfgPath)
			if err != nil {
				t.Fatal(err)
			}
			text := string(raw)
			if got := readTopLevelPortValue(text, "listen-port"); got != "18080" {
				t.Fatalf("落盘后 listen-port 应为 18080，实际 %q", got)
			}
			if tc.wantSub == "" {
				if strings.Contains(text, "sub-store-port") || strings.Contains(text, "sub_store_port") {
					t.Fatalf("缺废弃键时不得追加，实际 %q", text)
				}
			} else if got := readTopLevelPortValue(text, "sub-store-port"); got != tc.wantSub {
				t.Fatalf("废弃 sub-store-port 不得被改写，期望 %q 实际 %q（内容 %q）", tc.wantSub, got, text)
			}
		})
	}
}
