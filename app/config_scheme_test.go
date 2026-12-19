package app

// 本文件锁定 FIX-05 最后一项：updateConfig 必须与组保存入口对订阅源
// scheme 采用同一套放行标准（2026-12-04）。
//
// 【教训】第一版测试自己复刻了一份校验逻辑（containsBadScheme），
// 结果把 handler 里的校验整个删掉测试仍是绿的 —— 典型的 §30.5「测试假绿」。
// 现在全部走真实的 updateConfig handler，不再复刻任何判定。

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

// updateConfigTestApp 构造一个能跑 updateConfig 的最小 App。
// configPath 指向临时文件，保证测试不碰仓库真实配置。
func updateConfigTestApp(t *testing.T) (*App, string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("api-key: 'k'\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return &App{configPath: path}, path
}

// postConfig 把 content 作为 POST /api/config 的请求体，返回响应。
func postConfig(t *testing.T, app *App, content string) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/api/config", app.updateConfig)

	body, err := json.Marshal(map[string]string{"content": content})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/config", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

// groupConfigContent 生成一份最小可解析的配置文本。
func groupConfigContent(urls, recipientURLs []string) string {
	var b strings.Builder
	b.WriteString("api-key: 'test-admin-key'\n")
	b.WriteString("share-password: 'pw-123456789'\n")
	b.WriteString("groups:\n")
	b.WriteString("  - name: g1\n")
	b.WriteString("    enabled: true\n")
	b.WriteString("    urls:\n")
	for _, u := range urls {
		b.WriteString("      - '" + u + "'\n")
	}
	if len(recipientURLs) > 0 {
		b.WriteString("recipient-url:\n")
		for _, u := range recipientURLs {
			b.WriteString("  - '" + u + "'\n")
		}
	}
	return b.String()
}

// 组级订阅地址里的危险 scheme 必须经 updateConfig 被拒（真实 handler）。
//
// 变异验证：把 updateConfig ④b 的 isValidSubURL 判断改成 false，
// 本测试立刻变红（响应从 400 变 200 且文件被写入）。
func TestUpdateConfigRejectsDangerousSubURLScheme(t *testing.T) {
	cases := []string{
		"file:///etc/passwd",
		"ftp://example.com/sub",
		"data:text/plain;base64,eA==",
		"./relative/path",
	}

	for _, bad := range cases {
		t.Run(bad, func(t *testing.T) {
			app, path := updateConfigTestApp(t)
			before, _ := os.ReadFile(path)

			content := groupConfigContent([]string{bad}, nil)
			w := postConfig(t, app, content)

			if w.Code != http.StatusBadRequest {
				t.Fatalf("危险 scheme %q 应 400，实际 %d body=%s", bad, w.Code, w.Body.String())
			}
			// 必须真的没写盘
			after, _ := os.ReadFile(path)
			if string(after) != string(before) {
				t.Fatal("被拒绝的配置仍写入了磁盘")
			}
		})
	}
}

// 正常的 http/https 与站内相对引用必须放行（且真的写盘）；
// 回环绝对地址必须拒绝。
//
// 回环不可作订阅源：保存、预检与运行期（proxy/group_fetch.go）现在同一判据
// config.ValidateSubURL。旧实现保存放行、运行期拒绝，本用例曾把
// http://localhost:8199/sub 当合法地址；统一后它是 400。
func TestUpdateConfigAcceptsValidSubURLs(t *testing.T) {
	app, path := updateConfigTestApp(t)
	content := groupConfigContent([]string{
		"https://example.com/sub.yaml",
		"/group/free-a/all.yaml",
	}, nil)

	w := postConfig(t, app, content)
	if w.Code != http.StatusOK {
		t.Fatalf("正常订阅地址应 200，实际 %d body=%s", w.Code, w.Body.String())
	}
	onDisk, _ := os.ReadFile(path)
	if !strings.Contains(string(onDisk), "example.com/sub.yaml") {
		t.Fatal("合法配置未写入磁盘")
	}

	// 回环绝对地址：与运行期同判拒绝，且不得写盘。
	before, _ := os.ReadFile(path)
	w = postConfig(t, app, groupConfigContent([]string{"http://localhost:8199/sub"}, nil))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("回环绝对地址应 400（保存/预检/运行期同判），实际 %d body=%s", w.Code, w.Body.String())
	}
	after, _ := os.ReadFile(path)
	if string(after) != string(before) {
		t.Fatal("被拒绝的回环地址仍写入了磁盘")
	}
}

// 反向守护：recipient-url 里的非 HTTP 协议绝不能被拒。
//
// 没有这条，把校验写成「整份文件所有 URL 都必须 http/https」也能通过上面两条，
// 但会把所有用户的通知配置全部拒掉。
func TestUpdateConfigDoesNotRejectRecipientURLSchemes(t *testing.T) {
	app, _ := updateConfigTestApp(t)
	content := groupConfigContent([]string{"https://example.com/sub.yaml"}, []string{
		"ntfy://mytopic",
		"tgram://1234567890:AAEfake-token/-1002149239223",
		"bark://api.day.app/BarkKey123",
		"dingtalk://xxxxx@xxxxxxx",
	})

	w := postConfig(t, app, content)
	if w.Code != http.StatusOK {
		t.Fatalf("recipient-url 的非 HTTP 协议被误拒，实际 %d body=%s", w.Code, w.Body.String())
	}
}

// 前置：isValidSubURL 的纯函数边界（这条不替代上面三条，只是补边界）。
func TestIsValidSubURLBoundary(t *testing.T) {
	cases := []struct {
		url  string
		want bool
	}{
		{"https://a.com/x", true},
		{"HTTP://A.COM/x", true},
		{"/group/x/all.yaml", true},
		{"file:///etc/passwd", false},
		{"ftp://a.com", false},
		{"", false},
		{"example.com", false},
	}
	for _, c := range cases {
		if got := isValidSubURL(c.url); got != c.want {
			t.Errorf("isValidSubURL(%q) = %v，期望 %v", c.url, got, c.want)
		}
	}
}
