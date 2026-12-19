package app

// R5 第 5 轮网络修复（appweb 区）：配置热重载的 mtime 消费口径。

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/config"
)

// TestR5ApplyConfigAfterSaveDoesNotSwallowConcurrentWrite 锁定：
// 加载期间文件被再次改写时，lastConfigMod 不得推进到「未加载的新 mtime」，
// 且必须置 pendingReload，让下一轮轮询再拉一次。
//
// 构造手法：配置里故意缺 api-key，ApplyConfigAfterSave -> onConfigChange
// 会在读完文件之后由 ensureCredentials 生成并落盘凭据（真实生产行为），
// 于是文件 mtime 在 onConfigChange 期间前进，正好复现「外部写 C 落在
// 读文件之后、推进 mtime 之前」的窗口。
//
// 修复前：defer 里按 defer 时刻的当前 mtime 推进，C 被记成已消费，
// 轮询见 mtime 无前进不再重试，C 的内容永久丢失（本用例三条断言全红）。
func TestR5ApplyConfigAfterSaveDoesNotSwallowConcurrentWrite(t *testing.T) {
	restoreGlobalConfig(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("listen-port: \"8199\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	app := New("", "", path)
	if err := app.InitConfigLoad(); err != nil {
		t.Fatal(err)
	}
	// 与 R9 用例同法：先对齐 interval，避免 onConfigChange 重建定时器。
	app.timerMu.Lock()
	app.interval = clampCheckInterval(config.GlobalConfig.CheckInterval)
	app.timerMu.Unlock()
	app.configModMu.Lock()
	app.lastConfigMod = time.Time{}
	app.configModMu.Unlock()

	before := mustMtime(t, path)
	if _, err := app.ApplyConfigAfterSave(); err != nil {
		t.Fatal(err)
	}
	after := mustMtime(t, path)
	if !after.After(before) {
		t.Fatalf("构造失败：onConfigChange 未改写配置，mtime 未前进（%v）", after)
	}
	if !app.pendingReload.Load() {
		t.Error("加载期间文件被改写，必须置 pendingReload")
	}
	app.configModMu.Lock()
	got := app.lastConfigMod
	app.configModMu.Unlock()
	if !got.Before(after) {
		t.Errorf("lastConfigMod 被推进到未加载的 mtime：got %v, file %v（轮询将不再重试）", got, after)
	}
	// 下一轮轮询必须仍能拉到这次写入并成功消费。
	if ok := app.tryReloadByModTime(); !ok {
		t.Fatal("加载期间的新写入必须在下一轮轮询被应用")
	}
}
