package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/config"
	"github.com/gin-gonic/gin"
)

// r3CaptureSlog 接管默认 logger（含 Info 级别），返回捕获缓冲。
func r3CaptureSlog(t *testing.T) *bytes.Buffer {
	t.Helper()
	buf := &bytes.Buffer{}
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return buf
}

// A3：sanitizeLogValue 必须覆盖 U+200E/U+200F/U+061C、C1 控制符（U+0080-009F）
// 与全部双向控制符；正常字符保持原样。
func TestSanitizeLogValueCoversBidiAndC1(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"LRM", "a\u200eb", "a_b"},
		{"RLM", "a\u200fb", "a_b"},
		{"ALM", "a\u061cb", "a_b"},
		{"C1_80", "a\u0080b", "a_b"},
		{"C1_85", "a\u0085b", "a_b"},
		{"C1_9F", "a\u009fb", "a_b"},
		{"LRE", "a\u202ab", "a_b"},
		{"RLO", "a\u202eb", "a_b"},
		{"LRI", "a\u2066b", "a_b"},
		{"PDI", "a\u2069b", "a_b"},
		{"中文夹控制符", "中文\u200e用户", "中文_用户"},
		{"正常保留", "normal-user_1", "normal-user_1"},
	}
	for _, tc := range cases {
		if got := sanitizeLogValue(tc.in); got != tc.want {
			t.Errorf("%s: sanitizeLogValue(%q)=%q want %q", tc.name, tc.in, got, tc.want)
		}
	}
}

// A3：redactAccessLogPath 前缀大小写不敏感，/SHARE/<码>/ 与 /SUB/<密码>/
// 同样打码，不得因大小写差异把完整凭据带进日志。
func TestAccessLogPathCaseInsensitiveRedaction(t *testing.T) {
	cases := []struct{ path, forbidden, wantSub string }{
		{"/SHARE/SECRETCODE/all.yaml", "SECRETCODE", "***"},
		{"/Share/ONLYCODE", "ONLYCODE", "***"},
		{"/SUB/MYPASSWORD/all.yaml", "MYPASSWORD", "***"},
		{"/Sub/ONLYPASS", "ONLYPASS", "***"},
	}
	for _, tc := range cases {
		got := redactAccessLogPath(tc.path)
		if strings.Contains(got, tc.forbidden) {
			t.Errorf("路径 %s 的凭据不得明文入日志，实际=%q", tc.path, got)
		}
		if !strings.Contains(got, tc.wantSub) {
			t.Errorf("路径 %s 应包含打码占位 %q，实际=%q", tc.path, tc.wantSub, got)
		}
	}
	if got := redactAccessLogPath("/SHARE/SECRETCODE/all.yaml"); got != "/share/***/all.yaml" {
		t.Fatalf("大小写变体应输出规范小写打码路径，实际=%q", got)
	}
	if got := redactAccessLogPath("/Sub/ONLYPASS"); got != "/sub/***" {
		t.Fatalf("大小写变体应输出规范小写打码路径，实际=%q", got)
	}
	// 经 formatAccessLog 整行也不得出现原始码
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/SHARE/SECRETCODE/all.yaml", nil)
	line := formatAccessLog(c, time.Now())
	if strings.Contains(line, "SECRETCODE") {
		t.Fatalf("访问日志不得含完整分享码，实际=%q", line)
	}
}

// A3：登录成功路径的 username 同样必须净化，不能只净化失败路径。
func TestR3LoginSuccessUsernameSanitized(t *testing.T) {
	app, _ := newAuthTestApp(t)
	a := app.currentAuth()
	a.Username = "ad\u200emin"
	if err := a.SetPassword("r3pass-123456"); err != nil {
		t.Fatalf("SetPassword 失败: %v", err)
	}
	router := setupAuthRouter(app)
	body, _ := json.Marshal(map[string]string{
		"username": a.Username,
		"password": "r3pass-123456",
	})
	buf := r3CaptureSlog(t)
	req := httptest.NewRequest(http.MethodPost, "/api/auth/login", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "203.0.113.88:4567"
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("登录应 200，实际 %d body=%s", w.Code, w.Body.String())
	}
	out := buf.String()
	if strings.Contains(out, "\u200e") {
		t.Fatalf("登录成功日志含原始 U+200E，实际=%q", out)
	}
	if !strings.Contains(out, "ad_min") {
		t.Fatalf("登录成功日志应净化 username 为 ad_min，实际=%q", out)
	}
}

// B1：resolveClientIP 的候选先剥端口/方括号再 ParseIP；非法候选 continue
// 向左扫描，全部非法才回退 remoteHost；可信 hop 带端口/方括号同样跳过。
func TestClientIPResolveHandlesPortAndBrackets(t *testing.T) {
	configureTrustedProxies([]string{"127.0.0.1", "10.0.0.1"})
	t.Cleanup(func() { configureTrustedProxies(nil) })

	cases := []struct {
		name string
		host string
		xff  string
		want string
	}{
		{"IPv4带端口", "127.0.0.1", "203.0.113.9:5555", "203.0.113.9"},
		{"IPv6带端口方括号", "127.0.0.1", "[2001:db8::1]:443", "2001:db8::1"},
		{"IPv6仅方括号", "127.0.0.1", "[2001:db8::1]", "2001:db8::1"},
		{"裸IPv6", "127.0.0.1", "2001:db8::1", "2001:db8::1"},
		{"右侧非法向左扫描", "127.0.0.1", "203.0.113.9:5555, not-an-ip", "203.0.113.9"},
		{"全非法回退来源", "127.0.0.1", "not-an-ip, bad:port:port", "127.0.0.1"},
		{"可信hop带端口跳过", "127.0.0.1", "203.0.113.9:5555, 10.0.0.1:8080", "203.0.113.9"},
		{"可信hop带方括号跳过", "127.0.0.1", "203.0.113.9, [10.0.0.1]:8080", "203.0.113.9"},
	}
	for _, tc := range cases {
		if got := resolveClientIP(tc.host, tc.xff); got != tc.want {
			t.Errorf("%s: resolveClientIP(%q,%q)=%q want %q", tc.name, tc.host, tc.xff, got, tc.want)
		}
	}

	// 回环默认 fail-closed：trusted 非空但未含回环时，回环来源不得采信 XFF。
	configureTrustedProxies([]string{"10.0.0.1"})
	if got := resolveClientIP("127.0.0.1", "203.0.113.9:5555"); got != "127.0.0.1" {
		t.Fatalf("trusted 未含回环时应回退 remoteHost，实际=%q", got)
	}
}

// B2：groupsSave 组挂 no-store；preview 请求体超 *http.MaxBytesError 时
// 应返回 413 而非通用 400。
func TestPreviewBodyLimit413AndGroupsSaveNoStore(t *testing.T) {
	restoreGlobalConfig(t)
	config.GlobalConfig = &config.Config{APIKey: "admin-key-r3", SubscriptionKey: "sub-r3"}
	app := &App{configPath: filepath.Join(t.TempDir(), "config.yaml")}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	app.registerAPIRoutes(r)

	post := func(path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-API-Key", "admin-key-r3")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	// groupsSave 组（即使业务校验 400）必须带 Cache-Control: no-store。
	wSave := post("/api/groups", `{"groups":[]}`)
	if wSave.Code == http.StatusOK {
		t.Fatalf("空 groups 应被拒绝，实际 200")
	}
	if got := wSave.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("/api/groups 响应应带 Cache-Control: no-store，实际=%q", got)
	}

	// preview 超过 10MB 上限：识别 *http.MaxBytesError 返回 413。
	big := fmt.Sprintf(`{"group":{"name":"r3probe","urls":[],"local_content":%q}}`, strings.Repeat("x", 11<<20))
	wPrev := post("/api/groups/preview", big)
	if wPrev.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("preview 超限应 413，实际 %d body=%.120s", wPrev.Code, wPrev.Body.String())
	}
	if !strings.Contains(wPrev.Body.String(), "过大") {
		t.Fatalf("preview 413 应给出体积超限文案，实际=%s", wPrev.Body.String())
	}
}
