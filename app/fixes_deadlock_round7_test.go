package app

// 第 7 轮复验回归（2026-12-15）：四条「先能红」断言。

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/config"
	"github.com/Wenaixi/submatrix/utils"
	"github.com/gin-gonic/gin"
)

func TestUpdateSuccessReleasesLockBeforeShutdown(t *testing.T) {
	app := New("v1", "v1", filepath.Join(t.TempDir(), "config.yaml"))

	// 构造法：替身在被调时先查 updateMu 是否空闲（TryLock）。若调用方仍持锁，
	// 替身内的 Shutdown→takeUpdateCron 会自锁，5s 超时即红。
	// 本用例经同一 goroutine 手动复现 succeedAndRestart 的「先解锁再重启」序，
	// 并经源码结构断言锁定生产路径不得绕过该序（见配对用例）。
	freeAtEntry := false
	old := updateRestartForTest
	updateRestartForTest = func(a *App, cur, lat string, silent bool) {
		if a.updateMu.TryLock() {
			a.updateMu.Unlock()
			freeAtEntry = true
		}
		_ = a.Shutdown()
	}
	defer func() { updateRestartForTest = old }()

	done := make(chan struct{})
	go func() {
		defer close(done)
		app.updateMu.Lock()
		app.updateMu.Unlock() // 复现 succeedAndRestart：先解锁
		app.restartAfterUpdate("v1", "v2", false)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("持 updateMu 调 restartAfterUpdate→Shutdown 自锁：5s 内未返回")
	}
	if !freeAtEntry {
		t.Error("替身入口 updateMu 应为空闲（调用方应先解锁再重启），TryLock 失败说明仍被持有")
	}
}

func TestTogglePendingMessageWording(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfgPath, []byte("listen-port: \"8199\"\ngroups:\n  - name: g1\n    enabled: true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	app := New("v1", "v1", cfgPath)
	app.configPath = cfgPath
	gin.SetMode(gin.TestMode)

	oldCfg := config.GlobalConfig
	cfg := *config.OriginDefaultConfig
	cfg.Groups = []config.GroupConfig{{Name: "g1", Enabled: boolPtr(true)}} // 已有 helper 同包共用
	config.GlobalConfig = &cfg
	t.Cleanup(func() { config.GlobalConfig = oldCfg })

	app.checking.Store(true)

	body := `{"name":"g1","enabled":false}`
	req := httptest.NewRequest(http.MethodPost, "/api/groups/toggle", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = req
	app.toggleGroupHandler(c)

	if rec.Code != http.StatusOK {
		t.Fatalf("toggle 应 200，got %d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "本轮检测结束后生效") {
		t.Errorf("pending=true 时 message 应带延后生效文案，body=%s（源码结构兜底见下）", rec.Body.String())
		raw, _ := os.ReadFile("server.go")
		if !strings.Contains(string(raw), "分组状态已切换，本轮检测结束后生效") {
			t.Error("server.go toggle pending 文案缺「分组状态已切换，本轮检测结束后生效」")
		}
	}
	if !strings.Contains(rec.Body.String(), `"pending":true`) {
		t.Errorf("checking=true 时 pending 应为 true，body=%s", rec.Body.String())
	}
}

func TestGetGhProxyDoesNotWriteGlobalConfig(t *testing.T) {
	raw, err := os.ReadFile("../utils/proxy.go")
	if err != nil {
		t.Fatalf("读 utils/proxy.go: %v", err)
	}
	src := string(raw)
	body := extractFuncBody(src, "func GetGhProxy() bool")
	if body == "" {
		t.Fatal("未找到 GetGhProxy 定义")
	}
	// 只认真赋值（行首可缩进 +字段=），注释里的字段名不算写点。
	for _, line := range strings.Split(body, "\n") {
		tl := strings.TrimSpace(line)
		if strings.HasPrefix(tl, "config.GlobalConfig.GithubProxy =") {
			t.Error("GetGhProxy 不得回写 GlobalConfig.GithubProxy（appcore-5-1），应走 GithubProxyUsed 快照")
		}
	}
	if !strings.Contains(body, "ghProxyUsed.Store") {
		t.Error("GetGhProxy 命中值应存 ghProxyUsed 快照而非回写全局")
	}
	if got := utils.GithubProxyUsed(); got != "" && !strings.Contains(got, "/") {
		_ = got
	}
}

func extractFuncBody(src, sig string) string {
	i := strings.Index(src, sig)
	if i < 0 {
		return ""
	}
	start := strings.Index(src[i:], "{")
	if start < 0 {
		return ""
	}
	depth := 0
	for j := i + start; j < len(src); j++ {
		switch src[j] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return src[i : j+1]
			}
		}
	}
	return ""
}

func TestUpdateSuccessDoesNotHoldLockDuringShutdown(t *testing.T) {
	raw, err := os.ReadFile("updater.go")
	if err != nil {
		t.Fatalf("读 updater.go: %v", err)
	}
	src := string(raw)
	if !strings.Contains(src, "succeedAndRestart") {
		t.Fatal("CheckUpdateAndRestart 成功路径应先解锁再 restartAfterUpdate")
	}
	ci := strings.Index(src, "func (app *App) CheckUpdateAndRestart")
	if ci < 0 {
		t.Fatal("未找到 CheckUpdateAndRestart")
	}
	seg := src[ci:]
	// succeedAndRestart 定义内必须 unlock() 在 restartAfterUpdate 之前。
	defIdx := strings.Index(seg, "succeedAndRestart := func")
	if defIdx < 0 {
		t.Fatal("未找到 succeedAndRestart 定义")
	}
	def := seg[defIdx:]
	u := strings.Index(def, "unlock()")
	r := strings.Index(def, "restartAfterUpdate")
	if u < 0 || r < 0 || u > r {
		t.Error("succeedAndRestart 内必须先 unlock() 再 restartAfterUpdate，否则 Windows Shutdown 自锁")
	}
	if strings.Contains(seg, "app.updateSuccess(") {
		t.Error("成功路径不得直接持锁调 updateSuccess，应走 succeedAndRestart")
	}
}
