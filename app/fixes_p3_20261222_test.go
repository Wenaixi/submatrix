package app

// 本文件锁定 2026-12-22 批次三重核实的 P3 缺陷修复：
// app-core-4、app-web-3、app-web-4、app-web-5、app-web-6。
// app-core-6 的断言在同批 speed_url_migrate_test.go 里
// （原 TestEnsureSubStorePath 改造而来）。
//
// 每条断言都必须在修复前的实现上失败：构造的是「旧实现会静默放行」
// 的输入，而不是只跑一遍正常路径。

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/config"
	"github.com/gin-gonic/gin"
	"github.com/goccy/go-yaml"
)

// TestQuoteYAMLScalarYAMLIndicatorPrefixes 固化 app-core-4：
// 以 YAML 指示符开头的值（[US]、- foo、*x 等）不加引号时会被解析成
// 序列、锚点或注释，或者被静默改值（null → 空串、0x10 → 整数）。
// 迁移写回前的 YAML 预检因此失败，且每次启动重试都失败，配置永久卡住。
//
// 修法不是枚举指示符，而是无条件双引号输出，所以判据用
// 「解析回来必须与原值逐字节相等」，而不是断言某种引号形态。
func TestQuoteYAMLScalarYAMLIndicatorPrefixes(t *testing.T) {
	cases := []string{
		"[US]", "- foo", "*x", "null", "~", "0x10",
		"&anchor", "!tag", "|block", ">fold", "%directive",
		"@at", "`tick", "{brace}", "? question", ": colon", ",comma",
	}
	for _, in := range cases {
		doc := "v: " + quoteYAMLScalar(in)
		var probe map[string]string
		if err := yaml.Unmarshal([]byte(doc), &probe); err != nil {
			t.Errorf("输入 %q 生成的不是合法 YAML %q: %v", in, doc, err)
			continue
		}
		if probe["v"] != in {
			t.Errorf("往返被改值: 输入 %q → 文档 %q → 解析 %q", in, doc, probe["v"])
		}
	}
}

// TestUpdateConfigValidatesGroupNames 固化 app-web-3：
// POST /api/config 此前完全不校验组名，而 POST /api/groups 会校验。
// 于是经整份配置保存可以写入 "../x"、Windows 保留名或大小写重复的组名，
// 落盘后 output/groups/<name>/ 与分享联动都会指向错误目录。
func TestUpdateConfigValidatesGroupNames(t *testing.T) {
	cases := []struct {
		name    string
		content string
	}{
		{
			"路径穿越",
			"api-key: 'k'\ngroups:\n  - name: ../x\n    urls:\n      - 'https://example.com/a.yaml'\n",
		},
		{
			"Windows 保留名",
			"api-key: 'k'\ngroups:\n  - name: CON\n    urls:\n      - 'https://example.com/a.yaml'\n",
		},
		{
			"大小写重复",
			"api-key: 'k'\ngroups:\n  - name: A\n    urls:\n      - 'https://example.com/a.yaml'\n  - name: a\n    urls:\n      - 'https://example.com/b.yaml'\n",
		},
		{
			"无订阅来源",
			"api-key: 'k'\ngroups:\n  - name: empty-src\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app, path := updateConfigTestApp(t)
			before, _ := os.ReadFile(path)
			w := postConfig(t, app, tc.content)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("应 400，实际 %d body=%s", w.Code, w.Body.String())
			}
			after, _ := os.ReadFile(path)
			if string(after) != string(before) {
				t.Fatal("被拒绝的配置仍写入了磁盘")
			}
		})
	}
}

// TestGetNodesViewSkipsInvalidGroupNames 固化 app-web-3 的第二半：
// 「全部组」模式此前直接拿 g.Name 拼路径。非法组名（../escape）会让
// filepath.Join 清理到组目录之外，读取任意位置的 nodes-view.json。
// 单组模式早已有 groupNamePattern 闸门，全部组模式必须同口径。
func TestGetNodesViewSkipsInvalidGroupNames(t *testing.T) {
	restoreConfigForTest(t)
	outDir := t.TempDir()
	config.Store(&config.Config{
		OutputDir: outDir,
		Groups:    []config.GroupConfig{{Name: "../escape"}},
	})

	// 穿越落点：outDir/escape/nodes-view.json。若循环不校验组名，
	// 它会被当成 "../escape" 组的视图合并进响应。
	escapeDir := filepath.Join(outDir, "escape")
	if err := os.MkdirAll(escapeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	payload := `{"group":"../escape","total":1,"alive":1,"skipped":0,"slow":0,"nodes":[{"name":"穿越节点"}]}`
	if err := os.WriteFile(filepath.Join(escapeDir, "nodes-view.json"), []byte(payload), 0o644); err != nil {
		t.Fatal(err)
	}

	app := &App{}
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/nodes-view", nil)
	app.getNodesView(c)

	if w.Code != http.StatusOK {
		t.Fatalf("应 200，实际 %d body=%s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "穿越节点") {
		t.Fatalf("非法组名不得参与路径拼接，实际响应: %s", w.Body.String())
	}
}

// TestUpdateConfigRejectsEmptyDocument 固化 app-web-4：
// 只有注释的 YAML 是合法文档，旧实现只拦 TrimSpace == ""，
// 于是它能穿过闸门把整份配置覆盖成空文档；重载后组列表清空、
// 凭据重新生成，响应却是 200。
func TestUpdateConfigRejectsEmptyDocument(t *testing.T) {
	cases := []struct{ name, content string }{
		{"仅注释", "# 只有注释\n"},
		{"注释与文档标记", "---\n# 只有注释\n"},
		{"空映射", "{}\n"},
		{"null 文档", "null\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app, path := updateConfigTestApp(t)
			before, _ := os.ReadFile(path)
			w := postConfig(t, app, tc.content)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("空文档应 400，实际 %d body=%s", w.Code, w.Body.String())
			}
			after, _ := os.ReadFile(path)
			if string(after) != string(before) {
				t.Fatal("空文档仍写入了磁盘")
			}
		})
	}
}

// TestLogoutRejectsCrossOrigin 固化 app-web-5：
// /api/auth/logout 注册在匿名组，且只验会话就轮换 session_secret。
// SameSite=Lax 不隔离同站兄弟子域，evil.panel.example 可以借浏览器
// 带上 Cookie 发 POST，把管理员的全部会话踢掉。
// 要求跨源 403 且密钥不变，同源仍 200 并轮换。
func TestLogoutRejectsCrossOrigin(t *testing.T) {
	app, _ := newAuthTestApp(t)
	if err := app.currentAuth().SetPassword("logout-origin-123456"); err != nil {
		t.Fatal(err)
	}
	router := setupAuthRouter(app)
	session := loginAndGetCookie(t, app, router, "logout-origin-123456")

	postWithOrigin := func(origin string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/auth/logout", strings.NewReader("{}"))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", origin)
		req.AddCookie(&http.Cookie{Name: SessionCookieName, Value: session})
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w
	}

	before := app.currentAuth().SessionSecret
	if w := postWithOrigin("https://evil.panel.example"); w.Code != http.StatusForbidden {
		t.Fatalf("跨源登出应 403，实际 %d body=%s", w.Code, w.Body.String())
	}
	if app.currentAuth().SessionSecret != before {
		t.Fatal("跨源登出不得轮换会话密钥")
	}

	if w := postWithOrigin("http://example.com"); w.Code != http.StatusOK {
		t.Fatalf("同源登出应 200，实际 %d body=%s", w.Code, w.Body.String())
	}
	if app.currentAuth().SessionSecret == before {
		t.Fatal("同源登出应轮换会话密钥")
	}
}

// TestServeShareFileContentTypeByExtension 固化 app-web-6：
// serveShareFile 用 c.String 恒返回 text/plain，singbox.json 也是，
// sing-box 客户端按 MIME 判断会直接拒绝导入。
// 类型必须按实际文件名（扩展名）给，不能按 target 传：
// serveShareAuto 在分享范围回退时会换成另一个文件，target 与真实文件不再对应。
func TestServeShareFileContentTypeByExtension(t *testing.T) {
	restoreConfigForTest(t)
	outDir := t.TempDir()
	config.Store(&config.Config{OutputDir: outDir})
	s := newMemStore(t)
	useTestStore(t, s)
	sh, err := s.Create("ctgrp", "", time.Time{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(outputDir(), "groups", "ctgrp")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"singbox.json": "{}\n",
		"all.yaml":     "proxies: []\n",
		"surge.conf":   "# proxy\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	cases := []struct{ file, want string }{
		{"singbox.json", "application/json; charset=utf-8"},
		{"all.yaml", "text/yaml; charset=utf-8"},
		{"surge.conf", "text/plain; charset=utf-8"},
	}
	for _, tc := range cases {
		t.Run(tc.file, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodGet, "/share/x/"+tc.file, nil)
			c.Params = gin.Params{{Key: "code", Value: sh.ID}}
			serveShareFile(c, sh.ID, tc.file, "203.0.113.1")
			if w.Code != http.StatusOK {
				t.Fatalf("应 200，实际 %d body=%s", w.Code, w.Body.String())
			}
			if got := w.Header().Get("Content-Type"); got != tc.want {
				t.Fatalf("%s 的 Content-Type = %q，期望 %q", tc.file, got, tc.want)
			}
		})
	}
}
