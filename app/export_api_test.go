package app

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
	"github.com/gin-gonic/gin"
)

// exportRouter 组装一个最小进程内路由，只挂导出相关的两个端点。
// 中间件注入 outputDir 而不是让 handler 自己算，是为了把「产物目录从哪来」
// 与「导出怎么做」解耦：真实环境由路由中间件注入（Task 8）。
func exportRouter(app *App, outputDir string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/api/export/links", func(c *gin.Context) {
		c.Set("outputDir", outputDir)
		app.handleExportLinks(c)
	})
	r.GET("/api/export/:name/:file", func(c *gin.Context) {
		c.Set("outputDir", outputDir)
		app.handleExportFile(c)
	})
	return r
}

// stringsContains 是 strings.Contains 的短别名，只为让断言读起来短一些。
func stringsContains(haystack, needle string) bool {
	return strings.Contains(haystack, needle)
}

// boolPtr 构造 *bool，GroupConfig.Enabled 是指针语义：
// nil 表示沿用默认（启用），显式 false 才是禁用。
func boolPtr(v bool) *bool { return &v }

// restoreGlobalConfig 备份并恢复全局配置。
// 本测试会替换 config.GlobalConfig，若不还原会污染同包其他测试。
func restoreGlobalConfig(t *testing.T) {
	t.Helper()
	old := config.GlobalConfig
	t.Cleanup(func() { config.GlobalConfig = old })
}

func TestExportLinksIncludesAllEnabledGroups(t *testing.T) {
	restoreGlobalConfig(t)
	dir := t.TempDir()
	config.GlobalConfig = &config.Config{
		PublicURL: "https://sub-s.wenxi.dev",
		APIKey:    "admin-key-never-exported",
		// 导出的链接必须带订阅凭据，而不是管理凭据。
		SubscriptionKey: "test-key-abc",
		Groups: []config.GroupConfig{
			{Name: "free-a", Enabled: boolPtr(true)},
			{Name: "disabled-group", Enabled: boolPtr(false)},
			{Name: "free-b", Enabled: boolPtr(true)},
		},
	}
	app := &App{configPath: filepath.Join(dir, "config.yaml")}
	router := exportRouter(app, dir)

	req := httptest.NewRequest(http.MethodGet, "/api/export/links", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("应返回 200，实际 %d: %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if !stringsContains(body, "free-a") || !stringsContains(body, "free-b") {
		t.Errorf("应包含已启用的组: %s", body)
	}
	if stringsContains(body, "disabled-group") {
		t.Errorf("不应包含已禁用的组: %s", body)
	}
	if !stringsContains(body, "https://sub-s.wenxi.dev/group/free-a") {
		t.Errorf("base 应为 public-url 拼组路径: %s", body)
	}
	if !stringsContains(body, "test-key-abc") {
		t.Errorf("应下发订阅凭据 token: %s", body)
	}
	// 反向断言：导出的链接绝不能内嵌管理凭据，否则拿到订阅链接即可改服务器配置。
	if stringsContains(body, "admin-key-never-exported") {
		t.Fatalf("导出链接泄露了管理凭据: %s", body)
	}
}

func TestExportFileServesGroupFile(t *testing.T) {
	dir := t.TempDir()
	groupDir := filepath.Join(dir, "groups", "free-a")
	if err := os.MkdirAll(groupDir, 0o755); err != nil {
		t.Fatalf("建目录失败: %v", err)
	}
	content := []byte("proxies:\n  - name: n1\n")
	if err := os.WriteFile(filepath.Join(groupDir, "all.yaml"), content, 0o644); err != nil {
		t.Fatalf("写文件失败: %v", err)
	}

	app := &App{}
	router := exportRouter(app, dir)

	req := httptest.NewRequest(http.MethodGet, "/api/export/free-a/all.yaml", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("下载应返回 200，实际 %d: %s", w.Code, w.Body.String())
	}
	if string(w.Body.Bytes()) != string(content) {
		t.Errorf("内容不一致")
	}
	if cd := w.Header().Get("Content-Disposition"); !stringsContains(cd, "attachment") {
		t.Errorf("应带 attachment 响应头，实际 %q", cd)
	}
}

func TestExportFileRejectsPathTraversal(t *testing.T) {
	dir := t.TempDir()
	app := &App{}
	router := exportRouter(app, dir)

	for _, bad := range []string{
		"../config.yaml", "..%2Fconfig.yaml", "free-a/../../etc/passwd", "..",
	} {
		req := httptest.NewRequest(http.MethodGet, "/api/export/"+bad, nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code == http.StatusOK {
			t.Errorf("路径穿越 %q 不应返回 200", bad)
		}
	}

	// 上面那条 "free-a/../../etc/passwd" 在 gin 路由层就 404 了，
	// 根本没进 handler，属于假通过。下面这条才是真正的防线验证：
	// ".." 能通过 gin 路由到达 handler，必须被 groupNamePattern 拦成 400，
	// 而不是靠路由层 404 蒙混过去。
	req := httptest.NewRequest(http.MethodGet, "/api/export/../all.yaml", nil)
	req.URL.Path = "/api/export/../all.yaml"
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Errorf("组名 %q 应被正则拦成 400，实际 %d", "..", w.Code)
	}
}

func TestExportFileRejectsIllegalGroupName(t *testing.T) {
	dir := t.TempDir()
	app := &App{}
	router := exportRouter(app, dir)

	req := httptest.NewRequest(http.MethodGet, "/api/export/bad..name/all.yaml", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Errorf("非法组名应返回 400，实际 %d", w.Code)
	}
}

// R6：显式回环 public-url 等同未配置，导出链接按请求基址给出。
// 此前 exportBaseURL 直读 PublicURL，会把 127.0.0.1 导出给远程用户。
func TestExportLinksLoopbackPublicURLUsesRequestBase(t *testing.T) {
	restoreGlobalConfig(t)
	dir := t.TempDir()
	config.GlobalConfig = &config.Config{
		PublicURL:       "http://127.0.0.1:8199",
		SubscriptionKey: "test-key-abc",
		Groups:          []config.GroupConfig{{Name: "g1", Enabled: boolPtr(true)}},
	}
	app := &App{configPath: filepath.Join(dir, "config.yaml")}
	router := exportRouter(app, dir)

	req := httptest.NewRequest(http.MethodGet, "http://sub.example.com/api/export/links", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("应返回 200，实际 %d: %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if !stringsContains(body, "http://sub.example.com/group/g1") {
		t.Errorf("回环 public-url 应按请求基址导出: %s", body)
	}
	if stringsContains(body, "127.0.0.1") {
		t.Errorf("导出链接不得包含回环地址: %s", body)
	}
}
