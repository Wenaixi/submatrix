package app

// R4 appweb 回归（2026-12-19）：体积上限 413 统一、GET /api/groups no-store、
// 访问日志点段归一 + 白名单打码、ApplyConfigAfterSave 失败不消费 mtime。
// 每条都构造能红的输入（11MB 体 / 点段凭据 / 坏 YAML），不是只跑正常路径。

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/config"
	"github.com/gin-gonic/gin"
)

// 11MB 超限：保存与预览两端必须同为 413 + 中文提示。
// 修复前保存端只回 400 并拼英文内部错误（http: request body too large）。
func TestR4GroupsBodyLimit413Unified(t *testing.T) {
	restoreGlobalConfig(t)
	config.GlobalConfig = &config.Config{APIKey: "admin-key-r4", SubscriptionKey: "sub-r4-1234567890abcd"}
	app := &App{configPath: filepath.Join(t.TempDir(), "config.yaml")}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	app.registerAPIRoutes(r)

	post := func(path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-API-Key", "admin-key-r4")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	pad := strings.Repeat("x", 11<<20)
	saveBody := fmt.Sprintf(`{"groups":[{"name":"r4probe","urls":[],"local_content":%q}]}`, pad)
	prevBody := fmt.Sprintf(`{"group":{"name":"r4probe","urls":[],"local_content":%q}}`, pad)

	for _, tc := range []struct{ name, path, body string }{
		{"保存", "/api/groups", saveBody},
		{"预览", "/api/groups/preview", prevBody},
	} {
		w := post(tc.path, tc.body)
		if w.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("%s端 11MB 应 413，实际 %d body=%.160s", tc.name, w.Code, w.Body.String())
		}
		body := w.Body.String()
		if !strings.Contains(body, "过大") {
			t.Fatalf("%s端 413 应给中文体积提示，实际=%s", tc.name, body)
		}
		if strings.Contains(body, "request body too large") {
			t.Fatalf("%s端不应回英文内部错误，实际=%s", tc.name, body)
		}
	}
}

// GET /api/groups 的响应含订阅源与本地内容摘要，必须 no-store；
// 其余 /api 路由不被一刀切（以 /api/status 无该头为反证）。
func TestR4GetGroupsNoStore(t *testing.T) {
	restoreGlobalConfig(t)
	config.GlobalConfig = &config.Config{APIKey: "admin-key-r4", SubscriptionKey: "sub-r4-1234567890abcd"}
	app := &App{configPath: filepath.Join(t.TempDir(), "config.yaml")}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	app.registerAPIRoutes(r)

	get := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("X-API-Key", "admin-key-r4")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	w := get("/api/groups")
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/groups 应 200，实际 %d body=%s", w.Code, w.Body.String())
	}
	if got := w.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("GET /api/groups 应带 Cache-Control: no-store，实际=%q", got)
	}
	if got := get("/api/status").Header().Get("Cache-Control"); got == "no-store" {
		t.Fatalf("no-store 不应扩散到其它 /api 路由，/api/status 实际=%q", got)
	}
}

// 访问日志：点段先归一，凭据段不可能被绕到后面；
// /share/、/sub/ 后除对外可分享产物名外全部掩码。
func TestR4AccessLogPathDotSegmentsAndWhitelist(t *testing.T) {
	cases := []struct{ path, want string }{
		{"/sub/./PASS", "/sub/***"},
		{"/sub/PASS/../PASS", "/sub/***"},
		{"/sub/x/../PASS/all.yaml", "/sub/***/all.yaml"},
		{"/share/CODE/./all.yaml", "/share/***/all.yaml"},
		{"/share/CODE/../CODE2/secret.txt", "/share/***/***"},
		{"/sub/PASS/mihomo.yaml", "/sub/***/mihomo.yaml"},
		{"/sub/PASS/history.yaml", "/sub/***/***"},
		{"/sub/PASS/ALL.YAML", "/sub/***/ALL.YAML"},
		{"/group/g1/all.yaml", "/group/g1/all.yaml"},
	}
	for _, tc := range cases {
		if got := redactAccessLogPath(tc.path); got != tc.want {
			t.Errorf("redactAccessLogPath(%q)=%q want %q", tc.path, got, tc.want)
		}
	}
	for _, in := range []string{"/sub/./PASS", "/sub/PASS/../PASS", "/share/./CODE/x/y"} {
		if got := redactAccessLogPath(in); strings.Contains(got, "PASS") || strings.Contains(got, "CODE") {
			t.Errorf("点段样本 %q 归一后仍残留凭据: %q", in, got)
		}
	}
}

// 订阅源 URL 校验只有一套口径：app.isValidSubURL 必须与
// config.ValidateSubURL（迁移/运行期/CLI 共用）逐样本同判。
// 修复前私有正则缺 ([?#].*)?，带 #tag 的组引用在保存/预检被拒；
// 回环绝对地址则相反（保存放行、运行期拒绝）。
func TestR4SubURLValidationUnified(t *testing.T) {
	cases := []struct {
		url string
		ok  bool
	}{
		{"/group/free-a/all.yaml", true},
		{"/group/free-a/all.yaml#free", true},
		{"/group/free-a/all.yaml?x=1", true},
		{"/group/free-a/history.yaml", false},
		{"/group/free-a/all.yaml/../all-raw.yaml", false},
		{"https://example.com/sub", true},
		{"http://127.0.0.1:8199/sub", false},
		{"http://localhost:8199/sub", false},
		{"http://[::1]/sub", false},
		{"file:///etc/passwd", false},
		{"ftp://example.com/x", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := isValidSubURL(tc.url); got != tc.ok {
			t.Errorf("isValidSubURL(%q)=%v want %v", tc.url, got, tc.ok)
		}
		if err := config.ValidateSubURL(tc.url); (err == nil) != tc.ok {
			t.Errorf("config.ValidateSubURL(%q)=%v，与 isValidSubURL 口径不一致", tc.url, err)
		}
	}
}

// ApplyConfigAfterSave 失败时不得推进 lastConfigMod、必须置 pendingReload；
// 修好文件后 3s 轮询路径能拿同一变更重试并成功。
func TestR4ApplyConfigAfterSaveFailureKeepsMtimePending(t *testing.T) {
	restoreGlobalConfig(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	valid := "api-key: r4key\nlisten-port: \"8199\"\nsubscription-key: sub-r4-1234567890abcd\n"
	if err := os.WriteFile(path, []byte(valid), 0o644); err != nil {
		t.Fatal(err)
	}
	app := New("", "", path)
	if err := app.InitConfigLoad(); err != nil {
		t.Fatal(err)
	}
	// 迁移可能留下 .bak：loadConfig 解析失败时会从备份自愈，
	// 有备份就永远构造不出失败分支。本用例要测的正是自愈也救不了的情形。
	baks, _ := filepath.Glob(path + ".bak.*")
	for _, b := range baks {
		if err := os.Remove(b); err != nil {
			t.Fatal(err)
		}
	}

	// 模拟一次「保存了坏 YAML」：内容不可解析且 mtime 前进。
	future := time.Now().Add(time.Hour)
	if err := os.WriteFile(path, []byte("api-key: [broken\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, future, future); err != nil {
		t.Fatal(err)
	}

	app.configModMu.Lock()
	before := app.lastConfigMod
	app.configModMu.Unlock()

	pending, err := app.ApplyConfigAfterSave()
	if err == nil {
		t.Fatal("坏 YAML 必须返回错误")
	}
	if pending {
		t.Error("失败是错误而非延后，不应报告 pending=true")
	}
	if !app.pendingReload.Load() {
		t.Fatal("失败分支必须置 pendingReload 作兜底")
	}
	app.configModMu.Lock()
	after := app.lastConfigMod
	app.configModMu.Unlock()
	if !after.Equal(before) {
		t.Fatalf("失败时不得推进 mtime：%v → %v（轮询会因此跳过重试）", before, after)
	}

	// 修好文件后，轮询路径必须还能应用同一变更。
	if err := os.WriteFile(path, []byte("api-key: r4key2\nlisten-port: \"8199\"\nsubscription-key: sub-r4-1234567890abcd\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	future2 := future.Add(time.Hour)
	if err := os.Chtimes(path, future2, future2); err != nil {
		t.Fatal(err)
	}
	if ok := app.tryReloadByModTime(); !ok {
		t.Fatal("修好文件后轮询应能应用（失败时 mtime 已被消费则会误判无变化）")
	}
}
