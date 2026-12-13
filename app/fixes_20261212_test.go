package app

// 本文件锁定 2026-12-12 配置与生命周期修复批次的回归契约。
//
// 对应评审 id：
//   - app-core-01 原子写：唯一临时名 + 备份先写后删且保留两份
//   - app-core-02 统一重载入口：抢不到重载权只记 pending，不算失败
//   - app-core-07 speed-test-url 行尾注释不得被当成值
//   - app-core-16 api-key 行尾注释不得被当成值（否则每次重启轮换 api-key）
//   - app-core-17 checking 单一释放点（强制重载路径）
//   - app-core-18 cron 字段读写收口
//   - app-core-04/13 Windows 自重启命令
//   - 胶水组交接：中止轮不落盘 + Shutdown 幂等
//
// 每条用例在修复前都必须是红的：改坏了这里就说明缺陷回来了。

import (
	"bytes"
	"runtime"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Wenaixi/submatrix/check"
	"github.com/robfig/cron/v3"
)

// TestWriteFileAtomicConcurrentWriters 两个并发写者各自写完整内容。
//
// 修复前所有写者共用 config.yaml.tmp：先 O_TRUNC 再写，两个写者交错写同一文件，
// 后一个 rename 甚至可能因为临时文件已被前一个搬走而失败。
// 断言：两次写入都必须成功，且最终发布的内容必须严格等于其中一份原始内容
// （rename 的原子性意味着不可能出现两者的混合）。
func TestWriteFileAtomicConcurrentWriters(t *testing.T) {
	// Windows 上并发 rename 到同一目标会返回 "Access is denied"：目标文件正被
	// 另一个写者持有，而 Windows 不允许覆盖已打开的文件。这是平台语义差异，
	// 不是 writeFileAtomic 的缺陷 —— 它的契约是「每个临时文件唯一 + rename
	// 原子发布」，在 POSIX 下并发写同一路径本就合法。CI 跑 Linux，这条在那里生效。
	if runtime.GOOS == "windows" {
		t.Skip("Windows 不允许并发 rename 覆盖同一目标文件，该断言仅在 POSIX 平台成立")
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")

	a := bytes.Repeat([]byte("A"), 256*1024)
	b := bytes.Repeat([]byte("B"), 256*1024)

	for round := 0; round < 10; round++ {
		errs := make([]error, 2)
		var wg sync.WaitGroup
		for i, payload := range [][]byte{a, b} {
			wg.Add(1)
			go func(i int, p []byte) {
				defer wg.Done()
				errs[i] = writeFileAtomic(path, p, 0o644)
			}(i, payload)
		}
		wg.Wait()

		for i, err := range errs {
			if err != nil {
				t.Fatalf("第 %d 轮写者 %d 失败: %v", round, i, err)
			}
		}

		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("第 %d 轮读回失败: %v", round, err)
		}
		if !bytes.Equal(got, a) && !bytes.Equal(got, b) {
			t.Fatalf("第 %d 轮发布的内容既不是 A 也不是 B（长度 %d，前 4 字节 %q）",
				round, len(got), got[:min(4, len(got))])
		}
	}

	// 唯一临时名 + defer 清理：结束后不得残留 .tmp 文件。
	if left, _ := filepath.Glob(filepath.Join(dir, "*.tmp*")); len(left) > 0 {
		t.Errorf("残留临时文件: %v", left)
	}
}

// TestBackupConfigFileKeepsTwoDistinctBackups 同秒内两次备份必须是两个不同文件。
//
// 修复前备份名只到秒：同一秒内两次备份同名，后一次截断前一次，等于没有备份；
// 而且是「先删全部旧备份、再写新备份」，写失败就落到零备份窗口。
func TestBackupConfigFileKeepsTwoDistinctBackups(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("api-key: k\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	p1, err := backupConfigFile(path)
	if err != nil {
		t.Fatalf("第一次备份失败: %v", err)
	}
	p2, err := backupConfigFile(path)
	if err != nil {
		t.Fatalf("第二次备份失败: %v", err)
	}
	if p1 == p2 {
		t.Fatalf("同一秒内两次备份落到同一个文件名: %s", p1)
	}

	matches, err := filepath.Glob(path + ".bak.*")
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 2 {
		t.Errorf("应保留 2 份备份（写新备份前不得删旧的），实际 %d 份: %v", len(matches), matches)
	}
	for _, m := range matches {
		raw, err := os.ReadFile(m)
		if err != nil {
			t.Errorf("读取备份 %s 失败: %v", m, err)
			continue
		}
		if string(raw) != "api-key: k\n" {
			t.Errorf("备份 %s 内容不完整: %q", m, string(raw))
		}
	}
}

// TestEnsureSpeedTestURLCommentOnlyValue 只有行尾注释时必须补 random。
//
// 修复前把 " # 关闭测速" 当成非空值，判定「用户已配置」而跳过；
// 而 YAML 侧该键解析为 null → SpeedTestURL 为空 → 所有组静默关掉测速。
func TestEnsureSpeedTestURLCommentOnlyValue(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want bool
	}{
		{"只有行尾注释", "speed-test-url: # 关闭测速\n", true},
		{"有无空格都算注释", "speed-test-url:#关闭测速\n", true},
		{"已有具体地址不动", "speed-test-url: https://example.com/t.bin\n", false},
		{"地址带 # 片段不动", "speed-test-url: https://example.com/t.bin#frag\n", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out, changed := ensureSpeedTestURL(c.in)
			if changed != c.want {
				t.Fatalf("changed=%v, want %v（输出 %q）", changed, c.want, out)
			}
			if c.want && !bytes.Contains([]byte(out), []byte("speed-test-url: \"random\"")) {
				t.Errorf("应写入 random，实际:\n%s", out)
			}
		})
	}
}

// TestEnsureSpeedTestURLIgnoresNestedKey 组内同名子键不得被当作顶层键。
//
// 修复前按 TrimSpace 前缀匹配，任意缩进的同名键都会被命中，再以零缩进重写，
// 那一行会被挪到顶层，破坏 YAML 结构。
func TestEnsureSpeedTestURLIgnoresNestedKey(t *testing.T) {
	in := "groups:\n  - name: a\n    speed-test-url:\n"
	out, changed := ensureSpeedTestURL(in)
	if !changed {
		t.Fatalf("顶层没有该键时应追加，实际原样返回:\n%s", out)
	}
	if !bytes.Contains([]byte(out), []byte("\n  - name: a\n    speed-test-url:\n")) {
		t.Errorf("组内子键被改动了:\n%s", out)
	}
	if !bytes.HasSuffix([]byte(out), []byte("speed-test-url: \"random\"\n")) {
		t.Errorf("应在末尾追加顶层键，实际:\n%s", out)
	}
}

// TestEnsureAPIKeyPersistedCommentOnlyValue api-key 只有注释时必须生成新值并落盘。
//
// 修复前取到 " # 待填" 判非空 → 不写盘；内存 APIKey 为空 → 每次重载/重启
// 都生成新的随机 key，所有用 api-key 的订阅链接与脚本集体失效。
func TestEnsureAPIKeyPersistedCommentOnlyValue(t *testing.T) {
	cases := []struct {
		name    string
		in      string
		want    string
		changed bool
	}{
		{"只有行尾注释", "api-key: # 待填\nother: 1\n", "api-key: \"K\"\nother: 1\n", true},
		{"注释带缩进空格", "api-key:   # 待填\n", "api-key: \"K\"\n", true},
		{"已有值带注释不动", "api-key: abc # 说明\n", "api-key: abc # 说明\n", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out, changed := ensureAPIKeyPersisted(c.in, "K")
			if changed != c.changed {
				t.Fatalf("changed=%v, want %v（输出 %q）", changed, c.changed, out)
			}
			if out != c.want {
				t.Errorf("内容不符:\n  期望 %q\n  实际 %q", c.want, out)
			}
		})
	}
}

// TestTryReloadByModTimeReportsLoadFailure 解析失败不得报告「重载成功」。
//
// 修复前 onConfigChange 无返回值、只打一行日志，tryReloadByModTime 仍然 return true，
// 于是 applyPendingReload 把 pendingReload 清掉 —— 本次变更永久丢弃，
// 而 lastConfigMod 已前进，后续轮询认为「没有新变化」不再重试。
func TestTryReloadByModTimeReportsLoadFailure(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("a: [unclosed\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	app := New("", "", path)
	app.pendingReload.Store(true)

	if ok := app.tryReloadByModTime(); ok {
		t.Error("配置解析失败时 tryReloadByModTime 返回 true，会清掉 pendingReload")
	}
	if !app.pendingReload.Load() {
		t.Error("pendingReload 应保持为真，等待下一轮重试")
	}
}

// ---- app-core-02 统一重载入口 ----

// TestApplyConfigAfterSaveDefersWhenAnotherReloadRuns 抢不到 reloading 时不得并发覆盖。
func TestApplyConfigAfterSaveDefersWhenAnotherReloadRuns(t *testing.T) {
	app := New("", "", filepath.Join(t.TempDir(), "config.yaml"))
	if !app.reloading.CompareAndSwap(false, true) {
		t.Fatal("测试前置：应能抢到 reloading")
	}
	defer app.reloading.Store(false)

	pending, err := app.ApplyConfigAfterSave()
	if err != nil {
		t.Fatalf("抢不到重载权不算失败，err=%v", err)
	}
	if !pending {
		t.Error("抢不到重载权时必须报告 pending=true，否则前端会显示「已立即生效」")
	}
	if !app.pendingReload.Load() {
		t.Error("必须置 pendingReload，否则本次变更再也不会被应用")
	}
}

// TestApplyConfigAfterSaveDefersWhileChecking 检测进行中保存只落盘、延后应用。
func TestApplyConfigAfterSaveDefersWhileChecking(t *testing.T) {
	app := New("", "", filepath.Join(t.TempDir(), "config.yaml"))
	app.checking.Store(true)

	pending, err := app.ApplyConfigAfterSave()
	if err != nil {
		t.Fatalf("检测进行中保存不应报错，err=%v", err)
	}
	if !pending {
		t.Error("检测进行中必须报告 pending=true")
	}
	if app.reloading.Load() {
		t.Error("提前返回时必须释放 reloading（defer 已覆盖，这里防回归）")
	}
}

// ---- app-core-17 checking 单一释放点 ----

// TestReloadByModTimeForceAppliesWhileChecking 强制路径必须在 checking 为真时也应用。
func TestReloadByModTimeForceAppliesWhileChecking(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("api-key: k\nlisten-port: \"8199\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	app := New("", "", path)
	app.checking.Store(true)

	if ok := app.reloadByModTime(true); !ok {
		t.Error("force 路径在 checking 为真时必须完成重载（否则延后应用永远失效）")
	}
}

// TestReloadByModTimeDefersWhenChecking 非强制路径在检测进行中必须延后。
func TestReloadByModTimeDefersWhenChecking(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("api-key: k\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	app := New("", "", path)
	app.checking.Store(true)
	app.cancel() // 让 waitForIdle 立刻放弃等待，避免测试真的空等 10 秒

	if ok := app.reloadByModTime(false); ok {
		t.Error("检测进行中不得完成重载")
	}
	if !app.pendingReload.Load() {
		t.Error("被延后时必须置 pendingReload")
	}
}

// ---- app-core-18 cron 字段的读写收口 ----

// TestSetCronRefusesAfterShutdown 关闭流程中不得发布新调度器。
func TestSetCronRefusesAfterShutdown(t *testing.T) {
	app := New("", "", "")

	first := cron.New()
	if !app.setCron(first) {
		t.Fatal("未进入关闭流程时应能发布调度器")
	}
	if got := app.takeCron(); got != first {
		t.Fatalf("takeCron 应返回刚发布的实例，got=%v", got)
	}
	if got := app.takeCron(); got != nil {
		t.Fatalf("第二次取出应为 nil，got=%v", got)
	}
	first.Stop()

	app.shuttingDown.Store(true)
	second := cron.New()
	if app.setCron(second) {
		t.Error("关闭流程中不得发布新调度器，否则它没有任何人停")
	}
	if got := app.takeCron(); got != nil {
		t.Errorf("被拒绝的调度器不得写入字段，got=%v", got)
	}
	second.Stop()
}

// ---- app-core-04 / app-core-13 Windows 自重启命令 ----

// TestSelfRestartCommandPassesEachArgSeparately 每个启动参数必须独立传递。
func TestSelfRestartCommandPassesEachArgSeparately(t *testing.T) {
	exe := filepath.Join("C:\\Program Files", "SubMatrix", "submatrix.exe")
	cmd := selfRestartCommand(exe)

	want := append([]string{exe}, os.Args[1:]...)
	if len(cmd.Args) != len(want) {
		t.Fatalf("参数个数不符：got %d (%q), want %d", len(cmd.Args), cmd.Args, len(want))
	}
	for i := range want {
		if cmd.Args[i] != want[i] {
			t.Errorf("第 %d 个参数不符：got %q, want %q", i, cmd.Args[i], want[i])
		}
	}
	if strings.Contains(strings.ToLower(cmd.Args[0]), "cmd.exe") {
		t.Errorf("不得经 cmd.exe 拼串启动，got %q", cmd.Args[0])
	}

	restarted := false
	for _, kv := range cmd.Env {
		if kv == "SUBS_CHECK_RESTARTED=1" {
			restarted = true
		}
	}
	if !restarted {
		t.Error("必须带 SUBS_CHECK_RESTARTED=1，避免子进程再走一次更新流程")
	}
}

// ---- 胶水组交接：中止轮不落盘 + Shutdown 幂等 ----

// TestCheckAbortedRecognizesBothSources 中止判定必须同时认两条来源。
func TestCheckAbortedRecognizesBothSources(t *testing.T) {
	app := New("", "", "")
	if app.checkAborted() {
		t.Fatal("正常状态不应判为中止")
	}

	check.ForceClose.Store(true)
	aborted := app.checkAborted()
	check.ForceClose.Store(false)
	if !aborted {
		t.Fatal("forceClose 为真时应判为中止")
	}

	app.cancel()
	if !app.checkAborted() {
		t.Fatal("ctx 取消时应判为中止")
	}
}

// TestShutdownIsIdempotent 多来源并发触发 Shutdown 时关闭流程只执行一次。
func TestShutdownIsIdempotent(t *testing.T) {
	app := New("", "", filepath.Join(t.TempDir(), "config.yaml"))
	var calls atomic.Int32
	app.watcherCancel = func() { calls.Add(1) }

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = app.Shutdown()
		}()
	}
	wg.Wait()

	if got := calls.Load(); got != 1 {
		t.Fatalf("关闭流程应只执行一次，watcherCancel 被调用 %d 次", got)
	}
	if err := app.Shutdown(); err != nil {
		t.Errorf("重复调用应返回 nil（关闭已完成，不是失败），got %v", err)
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("重复调用后又执行了一次关闭，calls=%d", got)
	}
}
