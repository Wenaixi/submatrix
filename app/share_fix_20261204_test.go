package app

// 本文件锁定 FIX-02（加密分享文件下载）与 CAND-07（可信代理注释口径）
// 两条 2026-12-04 的修复。两条测试都必须能真的变红 —— 见每条的「变异验证」注释。

import (
	"bytes"
	"html/template"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/Wenaixi/submatrix/config"
	"github.com/Wenaixi/submatrix/webui"
)

// newShareRouter 构造与 server.go 同形的分享路由，并挂上真实模板。
//
// 为什么要挂模板：renderSharePage 走 c.HTML(code, "share.html", data)，
// 没有 HTMLRender 时 gin 会 nil 解引用 panic。生产代码在
// server.go:103 用 ParseFS(webui.TemplatesFS, TemplatePattern) 挂载，
// 这里照同一范式（auth_middleware_test.go:210 已有先例）。
func newShareRouter(app *App, basePath string) *gin.Engine {
	r := gin.New()
	r.SetHTMLTemplate(template.Must(template.New("").ParseFS(webui.TemplatesFS, TemplatePattern)))
	// 与 server.go:352-355 完全一致的四条路由。
	// catch-all 单独注册不够：/sub/ 命中的是 SubPath+"/" 这条，
	// 而 /sub/:code 需要非空 code 段。
	r.GET(SubPath+"/:code/*filepath", app.handleEncryptedShare(basePath))
	r.GET(SubPath, app.handleEncryptedShare(basePath))
	r.GET(SubPath+"/", app.handleEncryptedShare(basePath))
	return r
}

// ---- FIX-02：加密分享的文件下载必须返回文件内容，不能返回列表页 ----

// 这条测试复刻真实浏览器路径，而不是直接调 handler：
//
//	模板 share.html:422 生成的 href 是 "/sub/all.yaml"（不带尾斜杠）。
//	路由是 gin catch-all（SubPath+":code/*filepath"），**必须尾斜杠才能匹配**，
//	所以浏览器会先收到 301，跳到 "/sub/all.yaml/" 再请求 —— 此时
//	code="all.yaml"、filepath="/"。
//
// 修复前：L264 只判 relPath == ""，"/" 漏进「无子路径 → 渲染列表页」分支，
// 点任何文件下载都拿到 HTML 列表页，订阅内容永远取不到。
//
// 变异验证：把 share_utils.go 的条件改回 `relPath == ""`，本测试立刻变红。
func TestEncryptedShareFileDownloadReturnsContent(t *testing.T) {
	gin.SetMode(gin.TestMode)

	// 造一份真实产物文件。用 t.TempDir 隔离，不碰仓库 output。
	dir := t.TempDir()
	const fileBody = "proxies:\n  - name: test-node\n"
	if err := os.WriteFile(filepath.Join(dir, "all.yaml"), []byte(fileBody), 0o644); err != nil {
		t.Fatal(err)
	}

	restoreGlobalConfig(t)
	config.GlobalConfig = &config.Config{SharePassword: "share-pw-123"}

	app := &App{}
	router := newShareRouter(app, dir)

	// 直接请求规范化后的地址 /sub/all.yaml/（等价于浏览器跟随 301 后的请求）。
	// 不走 301 是因为 httptest.Recorder 不跟随重定向，我们真正要验的是
	// 「尾斜杠形态下能否拿到文件」。
	req := httptest.NewRequest(http.MethodGet, SubPath+"/all.yaml/", nil)
	// 持有效分享 Cookie（等价于此前已验证过的浏览器）
	req.AddCookie(&http.Cookie{Name: subShareCookieName, Value: subShareCookieValue("share-pw-123")})

	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("持有效 Cookie 下载分享文件应返回 200，实际 %d，body=%s",
			w.Code, w.Body.String())
	}
	body := w.Body.String()

	// 核心断言：返回的是文件内容本身，不是列表页 HTML。
	if !strings.Contains(body, "test-node") {
		t.Fatalf("返回内容不是订阅文件本身（未含 test-node）。前 300 字节: %.300s", body)
	}
	// 排除「渲染了列表页」这一具体失败形态。
	if strings.Contains(body, "<html") || strings.Contains(body, "以下是可用的订阅文件") {
		t.Fatalf("返回的是分享列表页而非文件内容，说明落进了无子路径分支。body=%.400s", body)
	}
}

// 对照组：不带文件名时仍应渲染列表页。
// 没有这条，把「无子路径就返回列表页」整个删掉也能通过上一条 —— 假绿。
func TestEncryptedShareBareDirStillShowsListing(t *testing.T) {
	gin.SetMode(gin.TestMode)

	dir := t.TempDir()
	restoreGlobalConfig(t)
	config.GlobalConfig = &config.Config{SharePassword: "share-pw-123"}

	app := &App{}
	router := newShareRouter(app, dir)

	req := httptest.NewRequest(http.MethodGet, SubPath+"/", nil)
	req.AddCookie(&http.Cookie{Name: subShareCookieName, Value: subShareCookieValue("share-pw-123")})

	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("验证通过后访问分享根目录应返回列表页 200，实际 %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "以下是可用的订阅文件") {
		t.Fatalf("根目录应展示文件列表页，实际 body=%.300s", w.Body.String())
	}
}

// 未验证的访客拿不到文件：这条守住「修复没有把鉴权一起放宽」。
func TestEncryptedShareWithoutCookieStillBlocked(t *testing.T) {
	gin.SetMode(gin.TestMode)

	dir := t.TempDir()
	const fileBody = "proxies:\n  - name: secret-node\n"
	if err := os.WriteFile(filepath.Join(dir, "all.yaml"), []byte(fileBody), 0o644); err != nil {
		t.Fatal(err)
	}

	restoreGlobalConfig(t)
	config.GlobalConfig = &config.Config{SharePassword: "share-pw-123"}

	app := &App{}
	router := newShareRouter(app, dir)

	req := httptest.NewRequest(http.MethodGet, SubPath+"/all.yaml/", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code == http.StatusOK && strings.Contains(w.Body.String(), "secret-node") {
		t.Fatal("未持 Cookie 的请求拿到了文件内容，鉴权被放宽了")
	}
}

// ---- CAND-07：可信代理白名单为空的语义与警告 ----

// captureSlog 接管默认 logger，返回捕获缓冲与还原函数。
// slog.SetDefault 是全局的，必须用 Cleanup 还原，否则污染后续测试。
func captureSlog(t *testing.T) *bytes.Buffer {
	t.Helper()
	buf := &bytes.Buffer{}
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelWarn})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return buf
}

// 配了公网 public-url 但没配 trusted-proxy-ips → 必须警告。
// 这是 Cloudflare Tunnel 部署下「一人输错密码全体被封」的唯一提示。
func TestWarnTrustedProxyMissingOnPublicTunnel(t *testing.T) {
	restoreGlobalConfig(t)
	config.GlobalConfig = &config.Config{
		PublicURL:       "https://sub-s.wenxi.dev",
		TrustedProxyIPs: nil,
	}

	buf := captureSlog(t)
	warnTrustedProxyMissing()

	if !strings.Contains(buf.String(), "trusted-proxy-ips") {
		t.Fatalf("公网部署且白名单为空时应警告，实际日志: %q", buf.String())
	}
}

// 已配白名单 → 不警告。
func TestWarnTrustedProxySilentWhenConfigured(t *testing.T) {
	restoreGlobalConfig(t)
	config.GlobalConfig = &config.Config{
		PublicURL:       "https://sub-s.wenxi.dev",
		TrustedProxyIPs: []string{"173.245.48.0/20"},
	}

	buf := captureSlog(t)
	warnTrustedProxyMissing()

	if buf.Len() > 0 {
		t.Fatalf("已配白名单时不该警告，实际日志: %q", buf.String())
	}
}

// 本机直连部署（public-url 为空或回环）→ 不警告。
// 判定刻意保守，避免给不需要它的部署刷无用警告。
func TestWarnTrustedProxySilentOnLocalDeploy(t *testing.T) {
	cases := []struct {
		name      string
		publicURL string
	}{
		{"public-url 为空", ""},
		{"public-url 是 localhost", "http://localhost:8199"},
		{"public-url 是 127.0.0.1", "http://127.0.0.1:8199"},
		{"public-url 是 ::1", "http://[::1]:8199"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			restoreGlobalConfig(t)
			config.GlobalConfig = &config.Config{PublicURL: c.publicURL}

			buf := captureSlog(t)
			warnTrustedProxyMissing()

			if buf.Len() > 0 {
				t.Fatalf("本机部署不该警告，实际日志: %q", buf.String())
			}
		})
	}
}

// isLoopbackHostname 的纯函数边界。
func TestIsLoopbackHostname(t *testing.T) {
	cases := []struct {
		host string
		want bool
	}{
		{"localhost", true},
		{"LOCALHOST", true},
		{"127.0.0.1", true},
		{"::1", true},
		{"0.0.0.0", true},
		{"127.0.0.5", true},   // 整个 127/8 都是回环
		{"sub-s.wenxi.dev", false},
		{"101.33.78.136", false},
		{"10.8.0.6", false},   // 内网不是回环
	}
	for _, c := range cases {
		if got := isLoopbackHostname(c.host); got != c.want {
			t.Errorf("isLoopbackHostname(%q) = %v，期望 %v", c.host, got, c.want)
		}
	}
}
