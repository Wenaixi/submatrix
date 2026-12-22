package app

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
	"github.com/gin-gonic/gin"
)

// 构造一个 configPath 指向「内容非法 YAML」的 App：
// 读取成功、解析必然失败，从而精确命中两个 handler 的静默缺陷分支。
// 旧的实现会吞掉解析错误并返回 200，与本测试的 500 断言直接对立。
// 用非法内容而非只读文件，避免 Windows 下 os.Chmod 无法阻止写入的平台差异。
func newBrokenApp(t *testing.T) *App {
	t.Helper()
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfg, []byte("groups: [unclosed\n"), 0o644); err != nil {
		t.Fatalf("prepare config: %v", err)
	}
	return &App{configPath: cfg}
}

func TestSaveGroupsHandlerReportsWriteFailure(t *testing.T) {
	gin.SetMode(gin.TestMode)
	a := newBrokenApp(t)
	body := `{"groups":[{"name":"g1","urls":["https://example.com/a.yaml"]}]}`
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/groups", bytes.NewBufferString(body))
	c.Request.Header.Set("Content-Type", "application/json")

	a.saveGroupsHandler(c)

	if w.Code != http.StatusInternalServerError {
		t.Fatalf("写盘失败必须返回 500，实际 %d，body=%s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"error"`) {
		t.Fatalf("500 响应必须带 error 字段，实际 body=%s", w.Body.String())
	}
}

func TestToggleGroupHandlerReportsWriteFailure(t *testing.T) {
	gin.SetMode(gin.TestMode)
	a := newBrokenApp(t)
	// 必须先让目标组存在于全局配置，否则 handler 在找到组之前就返回 404，
	// 测不到写盘失败这一分支。
	enabled := true
	config.Mutate(func(c *config.Config) {
		c.Groups = []config.GroupConfig{{
			Name:    "g1",
			Enabled: &enabled,
			URLs:    []string{"https://example.com/a.yaml"},
		}}
	})
	t.Cleanup(func() { config.Mutate(func(c *config.Config) { c.Groups = nil }) })

	body := `{"name":"g1","enabled":true}`
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/groups/toggle", bytes.NewBufferString(body))
	c.Request.Header.Set("Content-Type", "application/json")

	a.toggleGroupHandler(c)

	if w.Code != http.StatusInternalServerError {
		t.Fatalf("写盘失败必须返回 500，实际 %d，body=%s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"error"`) {
		t.Fatalf("500 响应必须带 error 字段，实际 body=%s", w.Body.String())
	}
}
