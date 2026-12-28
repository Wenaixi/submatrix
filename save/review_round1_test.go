package save

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/check"
	"github.com/Wenaixi/submatrix/config"
)

// TestWriteGroupFileTmpRetriesWhileTargetOpen 锁定 sc-S1：
// Windows 上 os.ReadFile 打开目标时不共享删除，读者恰好持有时 rename
// 返回 Access is denied。组产物正是被并发下载读取的对象，写入方必须有界重试，
// 不能首轮失败即放弃（否则整组产物停在旧代）。
//
// 构造方式：持有目标文件的读句柄，等写方的临时文件出现（说明已进入
// writeGroupFileTmp），再持有一小段时间确保 rename 已尝试过，最后释放句柄。
// 无重试的实现此时早已返回错误；带重试的实现会在随后的重试里成功。
// 非 Windows 平台 rename 覆盖已打开文件本就成功，本用例退化为普通写入断言。
func TestWriteGroupFileTmpRetriesWhileTargetOpen(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "all.yaml")
	if err := os.WriteFile(target, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	reader, err := os.Open(target)
	if err != nil {
		t.Fatal(err)
	}
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		// 先等到临时文件出现，确认写方已进入 writeGroupFileTmp。
		waitTmpFile(t, dir)
		// 再持有一段时间：写 + Sync 是毫秒级，此时 rename 必然已尝试过。
		time.Sleep(150 * time.Millisecond)
		_ = reader.Close()
	}()

	done := make(chan error, 1)
	go func() { done <- writeGroupFileTmp(target, []byte("new")) }()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("目标文件短暂被读者持有时 rename 应重试成功，实际失败: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("写入未在 5 秒内结束")
	}
	<-closed
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "new" {
		t.Fatalf("目标内容 = %q, want %q", got, "new")
	}
}

// waitTmpFile 等到目录里出现 writeGroupFileTmp 的临时文件。
func waitTmpFile(t *testing.T, dir string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		entries, err := os.ReadDir(dir)
		if err == nil {
			for _, e := range entries {
				if strings.Contains(e.Name(), ".tmp.") {
					return
				}
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("等待临时文件出现超时")
}

// TestIsAliveResultSharedPredicate 锁定 sc-S2：可用判据只能有一份实现。
// save 层的端口闸曾内联复刻 `_state` 优先、缺失回退 skipped:bool 的判据，
// 与 check.CountAlive 各写一遍；任何一侧改动都会让「零可用守卫」与
// 「可用数统计」静默分叉。本用例要求 check 包导出单条判据并逐分支锁定语义。
func TestIsAliveResultSharedPredicate(t *testing.T) {
	cases := []struct {
		name  string
		proxy map[string]any
		want  bool
	}{
		{"无标记视为可用", map[string]any{"name": "a"}, true},
		{"_state=alive", map[string]any{"_state": "alive"}, true},
		{"_state=slow", map[string]any{"_state": "slow"}, false},
		{"_state=skipped", map[string]any{"_state": "skipped"}, false},
		{"旧标记 skipped:bool", map[string]any{"skipped": true}, false},
		{"_state 优先于 skipped:bool", map[string]any{"_state": "alive", "skipped": true}, true},
	}
	for _, c := range cases {
		if got := check.IsAliveResult(check.Result{Proxy: c.proxy}); got != c.want {
			t.Errorf("%s: IsAliveResult=%v, want %v", c.name, got, c.want)
		}
	}
	if check.IsAliveResult(check.Result{}) {
		t.Error("Proxy 为 nil 必须判为不可用")
	}
}

// TestTemplatePriorityOverrideBeforeOutput 锁定 sc-P4：
// docs-site/docs/Rules.md「模板来源的优先级」把全局 mihomo-overwrite-url 列为第 1、
// output/ 同名副本第 2。两者同时存在时，显式全局配置不得被静默忽略。
func TestTemplatePriorityOverrideBeforeOutput(t *testing.T) {
	outDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(outDir, "Mihomo-Rules-CDN.yaml"), []byte("# output 副本\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outDir, "override-template.yaml"), []byte("# override 模板\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	withSaveConfig(t, func(c *config.Config) {
		c.OutputDir = outDir
		// 回环地址在 fetchMihomoTemplate 中按产物目录内的同名文件读取。
		c.MihomoOverwriteURL = "http://127.0.0.1:8199/override-template.yaml"
	})

	got, err := fetchLocalOrAssetTemplate("Mihomo-Rules-CDN.yaml")
	if err != nil {
		t.Fatalf("不应报错：%v", err)
	}
	if string(got) != "# override 模板\n" {
		t.Fatalf("mihomo-overwrite-url 应优先于 output/ 同名模板，实际取到 %q", got)
	}
}
