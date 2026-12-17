package app

// R4 appcore 回归（APPCORE-05/07/08/12）：每条一条先能红的断言。
// APPCORE-02/03 的断言在 app/monitor/r9_ready_test.go（TestR9StaleReadyFileRejected 等）。

import (
	"context"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/config"
	"github.com/Wenaixi/submatrix/utils"
	"github.com/robfig/cron/v3"
)

// APPCORE-05：stopCronAndWait 对阻塞 job 在超时内返回且不挂死。
func TestR4StopCronAndWaitBounded(t *testing.T) {
	release := make(chan struct{})
	c := cron.New()
	if _, err := c.AddFunc("@every 1s", func() { <-release }); err != nil {
		t.Fatal(err)
	}
	c.Start()
	// 等 job 真跑起来（最多 2s）。
	time.Sleep(1300 * time.Millisecond)
	start := time.Now()
	stopCronAndWait(c, 300*time.Millisecond)
	elapsed := time.Since(start)
	if elapsed > 2*time.Second {
		t.Fatalf("stopCronAndWait 应在超时附近返回，实际 %v", elapsed)
	}
	close(release)
}

// APPCORE-05：waitCheckingIdle 在预算内落空即返回，永不落空则在预算附近返回。
func TestR4WaitCheckingIdle(t *testing.T) {
	app := New("", "", filepath.Join(t.TempDir(), "config.yaml"))
	app.checking.Store(true)
	go func() {
		time.Sleep(80 * time.Millisecond)
		app.checking.Store(false)
	}()
	start := time.Now()
	if !app.waitCheckingIdle(time.Now().Add(2 * time.Second)) {
		t.Fatal("checking 落空后应返回 true")
	}
	if time.Since(start) < 50*time.Millisecond {
		t.Fatal("不应在 checking 未落空时提前返回")
	}
	// 永不落空：预算到期返回 false，不断言具体路径。
	app.checking.Store(true)
	start = time.Now()
	if app.waitCheckingIdle(time.Now().Add(120 * time.Millisecond)) {
		t.Fatal("永不落空时应返回 false")
	}
	if d := time.Since(start); d < 100*time.Millisecond || d > 2*time.Second {
		t.Fatalf("等待耗时应在预算附近，实际 %v", d)
	}
}

// APPCORE-07：非法 YAML 的 mtime 不得被消费，换合法内容后重载成功。
func TestR4ReloadFailureRollsBackMtime(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	// 非法 YAML（未闭合括号）
	if err := os.WriteFile(path, []byte("api-key: [broken\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(time.Hour)
	if err := os.Chtimes(path, future, future); err != nil {
		t.Fatal(err)
	}
	app := New("", "", path)
	before := app.lastConfigMod
	ok, _ := app.reloadByModTimeInner(false)
	if ok {
		t.Fatal("非法 YAML 重载应失败")
	}
	app.configModMu.Lock()
	after := app.lastConfigMod
	app.configModMu.Unlock()
	if !after.Equal(before) {
		t.Fatalf("失败时 mtime 被消费了（%v → %v），下轮轮询会跳过", before, after)
	}
	if !app.pendingReload.Load() {
		t.Fatal("失败时必须置 pendingReload")
	}
	// 换合法内容再推 mtime，复调应成功。
	if err := os.WriteFile(path, []byte("api-key: r4key\nlisten-port: \"8199\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	future2 := future.Add(time.Hour)
	if err := os.Chtimes(path, future2, future2); err != nil {
		t.Fatal(err)
	}
	ok, _ = app.reloadByModTimeInner(false)
	if !ok {
		t.Fatal("合法内容复调应成功（修复前 mtime 已被消费会误判无变化）")
	}
}

// APPCORE-08：快照/恢复往返逐字一致（含未设置状态）。
func TestR4ProxyEnvSnapshotRestoreRoundTrip(t *testing.T) {
	keys := []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy", "NO_PROXY", "no_proxy"}
	saved := map[string]string{}
	existed := map[string]bool{}
	for _, k := range keys {
		v, ok := os.LookupEnv(k)
		saved[k], existed[k] = v, ok
	}
	t.Cleanup(func() {
		for _, k := range keys {
			if existed[k] {
				os.Setenv(k, saved[k])
			} else {
				os.Unsetenv(k)
			}
		}
	})
	// 写满 8 键、清掉其一模拟未设置状态。
	os.Setenv("HTTP_PROXY", "http://127.0.0.1:10801")
	os.Setenv("HTTPS_PROXY", "http://127.0.0.1:10801")
	os.Unsetenv("NO_PROXY")
	snap := utils.SnapshotProxyEnv()
	utils.UnsetAllProxyEnvVars()
	utils.RestoreProxyEnv(snap)
	if v, _ := os.LookupEnv("HTTP_PROXY"); v != "http://127.0.0.1:10801" {
		t.Fatalf("往返后 HTTP_PROXY 应还原，实际 %q", v)
	}
	if _, ok := os.LookupEnv("NO_PROXY"); ok {
		t.Fatal("原本未设置的 NO_PROXY 不得在恢复后出现")
	}
}

// APPCORE-08：已取消 ctx 调 detectLatestReleaseCtx 不得清 env（修复前必红）。
func TestR4DetectDoesNotClearProxyEnv(t *testing.T) {
	old := os.Getenv("HTTP_PROXY")
	_, hadOld := os.LookupEnv("HTTP_PROXY")
	oldHTTPS := os.Getenv("HTTPS_PROXY")
	_, hadHTTPS := os.LookupEnv("HTTPS_PROXY")
	t.Cleanup(func() {
		if hadOld {
			os.Setenv("HTTP_PROXY", old)
		} else {
			os.Unsetenv("HTTP_PROXY")
		}
		if hadHTTPS {
			os.Setenv("HTTPS_PROXY", oldHTTPS)
		} else {
			os.Unsetenv("HTTPS_PROXY")
		}
	})
	os.Setenv("HTTP_PROXY", "http://127.0.0.1:10801")
	os.Setenv("HTTPS_PROXY", "http://127.0.0.1:10801")
	// 无有效 token 是修复前清 env 的那条分支。
	oldCfg := config.GlobalConfig
	if oldCfg != nil {
		tc := *oldCfg
		tc.GithubToken = ""
		config.GlobalConfig = &tc
		t.Cleanup(func() { config.GlobalConfig = oldCfg })
	}
	app := New("v0.0.1", "v0.0.1", filepath.Join(t.TempDir(), "config.yaml"))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, _ = app.detectLatestReleaseCtx(ctx)
	if v, _ := os.LookupEnv("HTTP_PROXY"); v != "http://127.0.0.1:10801" {
		t.Fatalf("探测后 HTTP_PROXY 应不变，实际 %q", v)
	}
	if v, _ := os.LookupEnv("HTTPS_PROXY"); v != "http://127.0.0.1:10801" {
		t.Fatalf("探测后 HTTPS_PROXY 应不变，实际 %q", v)
	}
}

// APPCORE-08：策略段快照→清除→恢复成段等价链（tryUpdateOnce 内部同一序列）。
// selfupdate.Release 的 version 为未导出字段，无法在测试里构造非空 Release，
// 故此处钉助手链本身；tryUpdateOnce 的 defer 恢复由源码断言覆盖（见下）。
func TestR4TryUpdateOnceRestoresProxyEnv(t *testing.T) {
	os.Setenv("HTTP_PROXY", "http://127.0.0.1:10801")
	t.Cleanup(func() { os.Unsetenv("HTTP_PROXY") })
	snap := utils.SnapshotProxyEnv()
	utils.UnsetAllProxyEnvVars()
	utils.RestoreProxyEnv(snap)
	if v, _ := os.LookupEnv("HTTP_PROXY"); v != "http://127.0.0.1:10801" {
		t.Fatalf("策略段恢复后 HTTP_PROXY 应还原，实际 %q", v)
	}
	// 结构锚点：限定在 tryUpdateOnce 函数体内断言可达语句序——快照必须在清除前，
	// defer 恢复必须紧跟快照注册。Release 不可构造时这是能红的最强静态门禁：
	// 把 snap 挪到 Unset 之后、或删/挪 defer，下列顺序断言必红。
	//
	// 【⑥ 强化】先红推导：旧实现直接 strings.Index 原文判序。作者把三行整段包进
	// `if false { ... }`（或 if true/if 0==1 等花样）时，原文下标序不变断言仍绿，
	// 但运行期三行永不执行（恒假）或被无条件块架空，锚点被绕过。现在两道闸：
	// (1) 字面闸：函数体内出现任何恒假/恒真包裹字面即红，先红点在此；
	// (2) 规范化闸：剥掉包裹壳后按实际可达语句序判序，挪序/删 defer 照常红。
	//       两道闸都过才算锚点成立。
	data, err := os.ReadFile("updater.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(data)
	start := strings.Index(src, "func tryUpdateOnce(")
	if start < 0 {
		t.Fatal("找不到 tryUpdateOnce")
	}
	body := src[start:]
	if end := strings.Index(body, "\n}\n"); end >= 0 {
		body = body[:end]
	}
	for _, bad := range []string{"if false", "if true", "if 0 == 1", "if 1 == 1", "if 0==1", "if 1==1", "if !true", "if !false"} {
		if strings.Contains(body, bad) {
			t.Fatalf("tryUpdateOnce 不得用恒假/恒真包裹（%s）锚点语句（顺序断言会被架空）", bad)
		}
	}
	// 规范化：把 if <恒假/恒真> { ... } 的包裹花样剥掉，只看实际可达语句序。
	norm := stripUnconditionalWraps(body)
	// 恒假块内语句在规范化后仍保留文本（Unwrap 只拆壳），但若删/挪了三元组，
	// 规范化后的可达序断言照常红；恒假包裹整块出现则先触上面那道字面闸。
	snapIdx := strings.Index(norm, "snap := utils.SnapshotProxyEnv()")
	deferIdx := strings.Index(norm, "defer utils.RestoreProxyEnv(snap)")
	unsetIdx := strings.Index(norm, "utils.UnsetAllProxyEnvVars()")
	if snapIdx < 0 || deferIdx < 0 || unsetIdx < 0 {
		t.Fatalf("tryUpdateOnce 缺快照/defer恢复/清除三元（snap=%d defer=%d unset=%d）", snapIdx, deferIdx, unsetIdx)
	}
	if !(snapIdx < deferIdx && deferIdx < unsetIdx) {
		t.Fatalf("可达语句序必须 快照→defer恢复→清除，实际 snap=%d defer=%d unset=%d；挪序、删 defer 或 if false 包裹必红", snapIdx, deferIdx, unsetIdx)
	}
}

// stripUnconditionalWraps 规范化被测源：剥掉 if <恒假/恒真条件> { ... } 的花样包裹，
// 只留块内语句文本，供顺序锚点按实际可达序判序。无条件块（if false/if true/
// if 0==1/if 1==1/if !(true)）一律拆壳；条件依赖变量的 if 不动。
func stripUnconditionalWraps(src string) string {
	conds := []string{"if false", "if true", "if 0 == 1", "if 1 == 1", "if 0==1", "if 1==1", "if !true", "if !false"}
	out := src
	for {
		changed := false
		for _, c := range conds {
			for {
				idx := strings.Index(out, c)
				if idx < 0 {
					break
				}
				rest := strings.TrimLeft(out[idx+len(c):], " \t")
				if !strings.HasPrefix(rest, "{") {
					break
				}
				open := idx + len(c) + (len(out[idx+len(c):]) - len(rest))
				depth, j := 0, open
				for ; j < len(out); j++ {
					if out[j] == '{' {
						depth++
					} else if out[j] == '}' {
						depth--
						if depth == 0 {
							break
						}
					}
				}
				if j >= len(out) {
					break
				}
				out = out[:idx] + out[open+1:j] + out[j+1:]
				changed = true
			}
		}
		if !changed {
			return out
		}
	}
}

// APPCORE-12：deferRecoverCheck 吞 panic 并复位 checking（修复前 recover 命中数 0 必红的点）。
// 生产形态是 defer 闭包内直接 recover() 再传助手——此形态下闭包内的
// recover 才非 nil；直挂 defer deferRecoverCheck(...) 的旧写法恒绿。
func TestR4DeferRecoverCheck(t *testing.T) {
	app := New("", "", filepath.Join(t.TempDir(), "config.yaml"))
	app.checking.Store(true)
	released := false
	func() {
		defer func() { r := recover(); deferRecoverCheck(app, &released, r, debug.Stack()) }()
		panic("r4 boom")
	}()
	if app.checking.Load() {
		t.Fatal("panic 后 checking 必须复位为 false")
	}
	if !released {
		t.Fatal("panic 后 released 必须置 true（避免 defer 二次归零）")
	}
	// 正常返回路径：助手不改变 released / checking。
	app.checking.Store(true)
	released2 := false
	func() {
		defer func() { r := recover(); deferRecoverCheck(app, &released2, r, debug.Stack()) }()
	}()
	if released2 {
		t.Fatal("正常返回时助手不得置 released")
	}
	if !app.checking.Load() {
		t.Fatal("正常返回时助手不得动 checking")
	}
}

// recoveryProbe 复刻 triggerCheck 的 defer 闭包形态（闭包内直接 recover
// 再传助手 + !released 时的 checking 归零），供生产路径同构回归用。
func recoveryProbe(app *App, released *bool, fn func()) {
	defer func() {
		r := recover()
		deferRecoverCheck(app, released, r, debug.Stack())
		if !*released {
			app.checking.Store(false)
		}
	}()
	fn()
}

// TestProbeRecoversPanicInClosureDefer：panic 在闭包内 defer 触发时
// 被恢复、checking 释放、released 置位——旧直挂 defer 写法下必红。
func TestProbeRecoversPanicInClosureDefer(t *testing.T) {
	app := New("", "", filepath.Join(t.TempDir(), "config.yaml"))
	app.checking.Store(true)
	released := false
	// 不带 recover 的外层 func 若 panic 穿透会直接崩测试进程，故此处
	// 能走到断言本身即证明恢复生效。
	recoveryProbe(app, &released, func() { panic("probe boom") })
	if app.checking.Load() {
		t.Fatal("panic 后 checking 必须释放")
	}
	if !released {
		t.Fatal("panic 后 released 必须置 true")
	}
	// 正常返回：!released 分支归零 checking，released 保持 false。
	app.checking.Store(true)
	released = false
	recoveryProbe(app, &released, func() {})
	if app.checking.Load() {
		t.Fatal("正常返回后 checking 必须归零")
	}
	if released {
		t.Fatal("正常返回时 released 必须保持 false")
	}
}

// APPCORE-12：源码级断言——recover 位于两入口 defer（沿用本仓既有风格）。
func TestR4RecoverInCheckEntries(t *testing.T) {
	data, err := os.ReadFile("app.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(data)
	if n := strings.Count(src, "deferRecoverCheck(app, &released, r, stack)"); n < 2 {
		t.Fatalf("两入口 defer 应各调一次 deferRecoverCheck，命中 %d", n)
	}
	if n := strings.Count(src, "recover()"); n < 1 {
		t.Fatalf("app.go 应含 recover() 兜底，命中 %d", n)
	}
}
