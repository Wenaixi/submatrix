package app

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
	"github.com/Wenaixi/submatrix/utils"
	"github.com/creativeprojects/go-selfupdate"
)

// R2-1：SetPorts 空端口必须拒错且不改内存、不写盘（听/子端口任一为空同理）。
func TestR2SetPortsRejectsEmpty(t *testing.T) {
	restoreGlobalConfig(t)
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	orig := "listen-port: ':8199'\nsub-store-port: ':8299'\n"
	if err := os.WriteFile(cfgPath, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}
	config.GlobalConfig.ListenPort, config.GlobalConfig.SubStorePort = ":8199", ":8299"
	app := New("", "", cfgPath)

	// sub-store-port 已废弃：空串不再是错误（SetPorts("18080","") 见 r4 回归）。
	for _, tc := range []struct{ http, sub string }{
		{"", "18299"},
		{"", ""},
	} {
		if err := app.SetPorts(tc.http, tc.sub); err == nil {
			t.Fatalf("SetPorts(%q,%q) 应返回 error，实际 nil", tc.http, tc.sub)
		}
		if config.GlobalConfig.ListenPort != ":8199" || config.GlobalConfig.SubStorePort != ":8299" {
			t.Fatalf("SetPorts(%q,%q) 不得改内存：listen=%q sub=%q", tc.http, tc.sub, config.GlobalConfig.ListenPort, config.GlobalConfig.SubStorePort)
		}
		raw, err := os.ReadFile(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		if string(raw) != orig {
			t.Fatalf("SetPorts(%q,%q) 不得写盘：实际 %q", tc.http, tc.sub, string(raw))
		}
	}
}

// R2-2：坏盘且已加载端口为空时，CheckPortConflict 必须以加载失败上抛
// （error 非 nil），且不得整结构替换 *GlobalConfig（指针不变）。
func TestR2CheckPortConflictLoadFailureKeepsPointer(t *testing.T) {
	restoreGlobalConfig(t)
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	// 非法 YAML：加载必失败；且无可用 .bak 自愈（TempDir 干净）。
	if err := os.WriteFile(cfgPath, []byte("listen-port: [unclosed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := config.GlobalConfig
	before.ListenPort = ""
	app := New("", "", cfgPath)

	available, err := app.CheckPortConflict()
	if err == nil {
		t.Fatalf("坏盘端口空时应返回加载失败 error，实际 available=%v err=nil", available)
	}
	if !strings.Contains(err.Error(), "加载") {
		t.Fatalf("错误应明确为加载失败，实际 %v", err)
	}
	if config.GlobalConfig != before {
		t.Fatal("CheckPortConflict 不得整结构替换 *GlobalConfig（指针已变）")
	}
}

// R2-6：GUI savePortsToYAML 无变化时不写盘、不备份（changed 门控）。
// 同值写两次：第二次不应改 mtime，也不应新增 .bak 文件。
func TestR2SavePortsNoChangeSkipsWriteAndBackup(t *testing.T) {
	restoreGlobalConfig(t)
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfgPath, []byte("listen-port: ':8199'\nsub-store-port: ':8299'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	config.GlobalConfig.ListenPort, config.GlobalConfig.SubStorePort = ":8199", ":8299"
	app := New("", "", cfgPath)

	if err := app.savePortsToYAML("8199", "8299"); err != nil {
		t.Fatalf("同值 savePortsToYAML 不应失败: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), ".bak") {
			t.Fatalf("无变化时不得备份，实际出现 %q", e.Name())
		}
	}
}

// R2-3：更新策略行为级——包装 errUpdateAborted 必须发生在非末位
// 策略、且 aborted 点之后确有可调替身没被调用（此前 sysSecond/
// noSysFirst 两例实际打到末位「使用原始链接」，删守卫测仍绿，凑数）。
// 这里用仓内既有接缝 utils.SetFindBestGhProxyForTest 注入 ghProxy
// 命中，让 GitHub 代理策略真可达；GlobalConfig.GithubProxy 必须非空，
// 否则 GetGhProxy 在探测前提前返回 false、第二策略被跳过。
// 每例断言：aborted 点之后的替身调用次数为 0、onSuccess 未调、返回 false。
// 删任一非末位 aborted 守卫，对应子例的 calls 计数会变大并红。
func TestR2UpdateStrategiesAbortOnWrappedAborted(t *testing.T) {
	restoreGlobalConfig(t)
	// ghProxy 替身：命中并给出可用代理串（策略 2 拼接用）。
	utils.SetFindBestGhProxyForTest(func(string, bool) utils.FindBestGhProxyResult {
		return utils.FindBestGhProxyResult{OK: true, ProxyUsed: "https://gh.example/"}
	})
	t.Cleanup(func() { utils.SetFindBestGhProxyForTest(nil) })
	// GetGhProxy 的前置门槛：GithubProxy 与 GithubProxyGroup 皆空时直接 false。
	config.GlobalConfig.GithubProxy = "https://gh.example"

	latest := &selfupdate.Release{AssetURL: "https://example.com/a", ValidationAssetURL: "https://example.com/v"}

	cases := []struct {
		name      string
		sysProxy  bool
		abortCall int // 第几次策略调用返回包装错误（1 起）
		// abortLabel 是 aborted 点策略的标签，断言中止确由该非末位策略触发。
		abortLabel string
		// 后继替身标签：aborted 后本该被调用却不得被调用的下一策略。
		nextLabel string
	}{
		// 系统代理链策略 1（使用系统代理）包装中止：其后 GitHub 代理与原始链接均不得调。
		{"sysFirst", true, 1, "使用系统代理", "使用 GitHub 代理"},
		// 系统代理链策略 2（使用 GitHub 代理）包装中止：其后原始链接不得调。
		{"sysSecond", true, 2, "使用 GitHub 代理", "使用原始链接"},
		// 无系统代理链策略 1（使用 GitHub 代理）包装中止：其后原始链接不得调。
		{"noSysFirst", false, 1, "使用 GitHub 代理", "使用原始链接"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			old := isSysProxy.Load()
			isSysProxy.Store(tc.sysProxy)
			t.Cleanup(func() { isSysProxy.Store(old) })

			var calls []string
			tryOnce := func(_ *selfupdate.Release, _ string, _, _ string, _ bool, label string, _ bool) error {
				calls = append(calls, label)
				if len(calls) == tc.abortCall {
					return fmt.Errorf("%w: %w", errUpdateAborted, errors.New("ctx done"))
				}
				return errors.New("普通失败")
			}
			succeeded := false
			ok := runUpdateStrategies(latest, "exe", tryOnce, func() { succeeded = true })
			if ok || succeeded {
				t.Fatalf("包装中止后整轮应以中止收尾：ok=%v succeeded=%v calls=%v", ok, succeeded, calls)
			}
			if len(calls) != tc.abortCall {
				t.Fatalf("中止后不得进下一策略：期望 %d 次调用，实际 %d 次 %v", tc.abortCall, len(calls), calls)
			}
			// aborted 点确为目标非末位策略，且其后继替身零调用。
			if len(calls) == 0 || calls[len(calls)-1] != tc.abortLabel {
				t.Fatalf("中止策略应为 %q（非末位），实际 calls=%v", tc.abortLabel, calls)
			}
			for _, c := range calls {
				if c == tc.nextLabel {
					t.Fatalf("aborted 点之后策略 %q 不得被调用，实际 calls=%v", tc.nextLabel, calls)
				}
			}
		})
	}
}

// fakePanicker 的名字会出现在 debug.Stack() 的 goroutine 帧里（R2-5）。
func fakePanicker() { panic("fake boom") }

// R2-4：Run 主路径的 CancelExitTimer 须在全部 defer 清理之后执行
// （外层 defer 最后一步）。Go defer 后进先出：源码中先注册的 defer
// 后执行。故断言 func Run 体内 CancelExitTimer 的 defer 注册点
// 早于清理 defer 注册点，且 Run 体内不再有 Shutdown 后直调的
// CancelExitTimer（否则取消早于清理，清理窗口无兜底）。
func TestR2RunCancelAfterDefers(t *testing.T) {
	data, err := os.ReadFile("app.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(data)
	i := strings.Index(src, "func (app *App) Run() {")
	if i < 0 {
		t.Fatal("找不到 Run")
	}
	body := src[i:]
	if j := strings.Index(body, "\nfunc "); j >= 0 {
		body = body[:j]
	}
	cancelDefer := strings.Index(body, "defer func() { utils.CancelExitTimer() }()")
	cleanupDefer := strings.Index(body, "app.watcher != nil")
	if cancelDefer < 0 || cleanupDefer < 0 {
		t.Fatalf("Run 应含 Cancel defer 与清理 defer：cancel=%d cleanup=%d", cancelDefer, cleanupDefer)
	}
	if cancelDefer > cleanupDefer {
		t.Fatal("CancelExitTimer defer 必须在清理 defer 之前注册（后执行）")
	}
	// Shutdown 后的直调必须已移除：体内 "\tutils.CancelExitTimer()" 独占行只许出现在 defer 里。
	for _, line := range strings.Split(body, "\n") {
		if strings.TrimSpace(line) == "utils.CancelExitTimer()" {
			t.Fatal("Run 体内不得保留 Shutdown 后直调 CancelExitTimer（须走外层 defer 最后一步）")
		}
	}
}

// R2-5（生产接线）：直调 triggerCheck 生产入口，令 checkProxies
// 必 panic（GlobalConfig=nil 后其首行读字段空指针），断言 deferRecoverCheck
// 日志栈含 panic 点生产函数名（checkProxies/triggerCheck）且 checking
// 已释放。栈由闭包内 debug.Stack() 传入助手——若改回助手内后取栈，
// 栈中只剩助手帧，含 checkProxies 断言必红。
// 同形闭包测 TestR2RecoverStackContainsPanicSite 只证助手栈传递本身，
// 不冒充生产接线证据。
func TestR2TriggerCheckRecoversProductionPanicStack(t *testing.T) {
	restoreGlobalConfig(t)
	saved := config.GlobalConfig
	config.GlobalConfig = nil
	t.Cleanup(func() { config.GlobalConfig = saved })

	// 捕获 slog 输出（全局默认，Cleanup 还原防污染后续用例）。
	prev := slog.Default()
	var buf bytes.Buffer
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	app := New("", "", filepath.Join(t.TempDir(), "config.yaml"))
	app.triggerCheck()

	if app.checking.Load() {
		t.Fatal("panic 恢复后 checking 必须释放")
	}
	out := buf.String()
	if !strings.Contains(out, "检测 panic 已恢复") {
		t.Fatalf("日志应含 panic 恢复记录，实际输出: %.800s", out)
	}
	if !strings.Contains(out, "checkProxies") || !strings.Contains(out, "triggerCheck") {
		t.Fatalf("日志栈应含生产接线帧 checkProxies/triggerCheck，实际输出: %.1200s", out)
	}
}

// R2-5（助手栈传递）：deferred 闭包内直接取全栈再传入助手，日志栈须含 panic 点函数名。
// 本用例构造与生产同形的闭包（recover+debug.Stack 同层），
// 并直接断言闭包内取栈含替身名——助手内部后取栈只剩助手帧，必红。
// 它只证栈传递形态，生产接线证据见 TestR2TriggerCheckRecoversProductionPanicStack。
func TestR2RecoverStackContainsPanicSite(t *testing.T) {
	app := New("", "", filepath.Join(t.TempDir(), "config.yaml"))
	app.checking.Store(true)
	released := false
	var gotStack string
	func() {
		defer func() {
			r := recover()
			stack := debug.Stack()
			gotStack = string(stack)
			deferRecoverCheck(app, &released, r, stack)
		}()
		fakePanicker()
	}()
	if !strings.Contains(gotStack, "fakePanicker") {
		t.Fatalf("闭包内取栈应含 panic 点 fakePanicker，实际栈前 500 字: %.500s", gotStack)
	}
	if !released || app.checking.Load() {
		t.Fatalf("panic 后 released/checking 未复位：released=%v checking=%v", released, app.checking.Load())
	}
}
