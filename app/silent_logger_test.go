package app

// 本文件锁定静默日志中间件的判据（2026-12-01）。
//
// 背景：原判据是 marked && isInternalSource(RemoteAddr)，而本项目的生产形态是
// Cloudflare Tunnel —— cloudflared 在宿主机 127.0.0.1 回源，所有外部访客的
// RemoteAddr 都是回环地址，isInternalSource 恒为真。结果是任何匿名者只要带上
// ?from_subs_check_pro=true，自己的扫描、爆破、探测流量就完全不进访问日志。
//
// 现判据改为「标记 + 有效订阅凭据」。正向与反向断言必须成对存在：
// 只断言「匿名被记日志」，把静默功能整个删掉也能通过；
// 只断言「内部静默」，改回按来源判断也能通过。
//
// 因此本文件里 accessLogged 的期望值必须逐条核对：
// 默认所有人都该被记日志，只有「标记 + 有效凭据」这一种组合例外。

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/config"
	"github.com/gin-gonic/gin"
)

// accessLogged 跑一次中间件，返回本轮是否写了访问日志。
//
// gin.Logger() 在每次请求时读取 gin.DefaultWriter，因此按用例接管它即可观察，
// 不需要 TestMain 或全局 sink。
func accessLogged(t *testing.T, build func(*http.Request)) bool {
	t.Helper()
	gin.SetMode(gin.ReleaseMode)

	old := gin.DefaultWriter
	buf := &bytes.Buffer{}
	gin.DefaultWriter = buf
	t.Cleanup(func() { gin.DefaultWriter = old })

	r := gin.New()
	app := &App{}
	r.Use(app.silentLoggerMiddleware())
	// APPWEB-1：静默仅限 /group/ 前缀，故探针用组端点形态。
	r.GET("/group/g1/all.yaml", func(c *gin.Context) { c.Status(http.StatusOK) })
	r.GET("/probe", func(c *gin.Context) { c.Status(http.StatusOK) })

	// 建完路由再清空，把注册阶段的任何输出排除在断言之外
	buf.Reset()

	req := httptest.NewRequest(http.MethodGet, "/group/g1/all.yaml", nil)
	if build != nil {
		build(req)
	}
	r.ServeHTTP(httptest.NewRecorder(), req)

	return buf.Len() > 0
}

// withCreds 装一份独立配置，避免改动共享的 GlobalConfig 指针。
func withCreds(t *testing.T, apiKey, subKey string) {
	t.Helper()
	restoreGlobalConfig(t)
	config.GlobalConfig = &config.Config{APIKey: apiKey, SubscriptionKey: subKey}
}

func markQuery(r *http.Request) {
	q := r.URL.Query()
	q.Set(QueryFromCheck, "true")
	r.URL.RawQuery = q.Encode()
}

func markHeader(r *http.Request) { r.Header.Set(HeaderFromCheck, "true") }

// TestAccessLogRedactsPathCredentials 锁定路径段凭据打码（W-01）：
// query 里的 token 已打码，但 /share/<码>/ 与 /sub/<密码>/ 把凭据放在
// 路径段里，不补这层会以明文落进 /api/logs 可读的访问日志。
func TestAccessLogRedactsPathCredentials(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cases := []struct{ path, wantContains, forbidden string }{
		{"/share/SECRETCODE/all.yaml", "/share/***/all.yaml", "SECRETCODE"},
		{"/share/ONLYCODE", "/share/***", "ONLYCODE"},
		{"/sub/mypassword/all.yaml", "/sub/***/all.yaml", "mypassword"},
		{"/group/g1/all.yaml", "/group/g1/all.yaml", ""},
	}
	for _, tc := range cases {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, tc.path, nil)
		got := formatAccessLog(c, time.Now())
		if !strings.Contains(got, tc.wantContains) {
			t.Errorf("路径 %s 应包含 %q，实际日志行=%q", tc.path, tc.wantContains, got)
		}
		if tc.forbidden != "" && strings.Contains(got, tc.forbidden) {
			t.Errorf("路径 %s 的凭据 %q 不得明文进日志，实际=%q", tc.path, tc.forbidden, got)
		}
	}
}

// TestAccessLogRedactsCaseInsensitiveQueries 锁定 W2：
// ?TOKEN=SECRET 等大小写变体的凭据参数不得明文进访问日志；
// 六键（token/api_key/apikey/key/secret/password）与沿用至今的 code 全打码。
func TestAccessLogRedactsCaseInsensitiveQueries(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cases := []struct{ url, forbidden string }{
		{"/x?TOKEN=SECRET", "SECRET"},
		{"/x?Token=SECRET2", "SECRET2"},
		{"/x?API_KEY=SECRET3", "SECRET3"},
		{"/x?ApiKey=SECRET4", "SECRET4"},
		{"/x?Key=SECRET5", "SECRET5"},
		{"/x?SECRET=SECRET6", "SECRET6"},
		{"/x?password=SECRET7", "SECRET7"},
		{"/x?CODE=SECRET8", "SECRET8"},
		{"/x?a=1&TOKEN=SECRET9&b=2", "SECRET9"},
	}
	for _, tc := range cases {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, tc.url, nil)
		got := formatAccessLog(c, time.Now())
		if strings.Contains(got, tc.forbidden) {
			t.Errorf("URL %s 的凭据 %q 不得明文进日志（大小写不敏感打码），实际=%q", tc.url, tc.forbidden, got)
		}
		if !strings.Contains(got, "***") && !strings.Contains(got, "%2A%2A%2A") {
			t.Errorf("URL %s 应有打码占位，实际=%q", tc.url, got)
		}
	}
}

// TestSanitizeLogValueKeepsSingleLine 锁定 W2 净化辅助：
// 换行/ESC/行分隔符/双向控制符一律换 '_'，保证输出恒为单行。
func TestSanitizeLogValueKeepsSingleLine(t *testing.T) {
	cases := []struct{ in, want string }{
		{"a\nb", "a_b"},
		{"a\rb", "a_b"},
		{"a\x1b[31mb", "a_[31mb"},
		{"a\x00b", "a_b"},
		{"a\x7fb", "a_b"},
		{"a b", "a_b"},
		{"a b", "a_b"},
		{"ab", "a_b"},
		{"a‮b", "a_b"},
		{"a‭b", "a_b"},
		{"a⁦b", "a_b"},
		{"normal-user_1", "normal-user_1"},
	}
	for _, tc := range cases {
		got := sanitizeLogValue(tc.in)
		if got != tc.want {
			t.Errorf("sanitizeLogValue(%q)=%q want %q", tc.in, got, tc.want)
		}
		if strings.Count(got, "\n") != 0 {
			t.Errorf("净化后仍含换行 %q（输入 %q）", got, tc.in)
		}
	}
}

// TestMaskShareCode 锁定 W3：掩码仅前 4 位 + 长度，完整码不得出现。
func TestMaskShareCode(t *testing.T) {
	cases := []struct{ in, want string }{
		{"Ab3xK9mQ2zRv", "Ab3x…(12)"},
		{"Ab3xK", "Ab3x…(5)"},
		{"Ab3", "***" + "(3)"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := maskShareCode(tc.in); got != tc.want {
			t.Errorf("maskShareCode(%q)=%q want %q", tc.in, got, tc.want)
		}
	}
	if got := maskShareCode("Ab3xK9mQ2zRv"); strings.Contains(got, "K9mQ2zRv") {
		t.Errorf("完整码不得出现在掩码中：%q", got)
	}
}

// TestCorsWailsExactHost 锁定 CORS 来源判定（W-12）：
// 此前用子串 contains 判断，带 wails.localhost 子串的任意 Origin
// 都会被回显为 Allow-Origin。现在必须 url.Parse 后 Hostname 精确等于
// wails.localhost。注意带端口的真 Wails dev 源（:34115）应放行——
// 按 Hostname 比对（去端口）才能放行，按 Host 全串比对会误拒；
// evil 子域与 query trick 的 hostname 都不是 wails.localhost，仍被拒。
func TestCorsWailsExactHost(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cases := []struct {
		origin  string
		allowed bool
	}{
		{"https://wails.localhost", true},
		{"http://wails.localhost:34115", true}, // 真 Wails dev 源带端口，按 hostname 放行
		{"https://wails.localhost.evil.example", false},
		{"https://good.example/?wails.localhost", false},
		{"", true},
	}
	for _, tc := range cases {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodOptions, "/api/x", nil)
		if tc.origin != "" {
			c.Request.Header.Set("Origin", tc.origin)
		}
		corsWails(c)
		got := w.Header().Get("Access-Control-Allow-Origin")
		if tc.allowed && got != tc.origin {
			t.Errorf("Origin=%q 应放行，实际 Allow-Origin=%q", tc.origin, got)
		}
		if !tc.allowed && got != "" {
			t.Errorf("Origin=%q 不应放行，实际 Allow-Origin=%q", tc.origin, got)
		}
	}
}

// TestSilentLoggerRequiresCredential 是本轮安全修复的主断言：
// 匿名请求即使带上静默标记，也必须照常进访问日志。
//
// 两种标记载体都要覆盖，因为中间件两条都认，只堵一条等于没堵。
func TestSilentLoggerRequiresCredential(t *testing.T) {
	withCreds(t, "admin-key-abc", "")

	cases := []struct {
		name  string
		build func(*http.Request)
	}{
		{"查询参数伪造标记", markQuery},
		{"请求头伪造标记", markHeader},
		{"标记 + 错误凭据", func(r *http.Request) {
			markQuery(r)
			r.Header.Set("X-API-Key", "wrong-key")
		}},
		{"标记 + Bearer 伪造", func(r *http.Request) {
			markHeader(r)
			r.Header.Set("Authorization", "Bearer nope")
		}},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if !accessLogged(t, c.build) {
				t.Fatal("匿名请求带静默标记后仍不进访问日志，审计链被切断")
			}
		})
	}
}

// TestSilentLoggerSilencesValidInternal 确保静默功能本身还在：
// 带有效头凭据的内部自拉（/group/ 端点）不该刷访问日志。
func TestSilentLoggerSilencesValidInternal(t *testing.T) {
	const key = "sub-token-xyz"
	withCreds(t, "admin-key-abc", key)

	cases := []struct {
		name  string
		build func(*http.Request)
	}{
		{"X-API-Key", func(r *http.Request) {
			markHeader(r)
			r.Header.Set("X-API-Key", key)
		}},
		{"Bearer", func(r *http.Request) {
			markHeader(r)
			r.Header.Set("Authorization", "Bearer "+key)
		}},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if accessLogged(t, c.build) {
				t.Fatal("带有效头凭据的内部请求被写进了访问日志")
			}
		})
	}
}

// TestSilentLoggerAppWeb1 收窄回归：① query-only token 不静默；
// ② /api/* 带合法头+标记仍记日志（静默仅限 /group/）；③ /group/ 头凭据仍静默。
func TestSilentLoggerAppWeb1(t *testing.T) {
	const key = "sub-token-xyz"
	withCreds(t, "admin-key-abc", key)

	// ① query-only 合法 token + 标记 → 必须记日志。
	if !accessLogged(t, func(r *http.Request) {
		markQuery(r)
		q := r.URL.Query()
		q.Set("token", key)
		r.URL.RawQuery = q.Encode()
	}) {
		t.Fatal("query token 不得再获得静默（订阅者人人有）")
	}

	// ② /api/config 带合法头+标记 → 必须记日志（静默仅限 /group/）。
	{
		gin.SetMode(gin.ReleaseMode)
		old := gin.DefaultWriter
		buf := &bytes.Buffer{}
		gin.DefaultWriter = buf
		t.Cleanup(func() { gin.DefaultWriter = old })
		r := gin.New()
		r.Use((&App{}).silentLoggerMiddleware())
		r.GET("/api/config", func(c *gin.Context) { c.Status(http.StatusOK) })
		buf.Reset()
		req := httptest.NewRequest(http.MethodGet, "/api/config?from_subs_check_pro=true", nil)
		req.Header.Set("X-API-Key", key)
		r.ServeHTTP(httptest.NewRecorder(), req)
		if buf.Len() == 0 {
			t.Fatal("/api/* 带合法凭据也不得静默（静默仅限 /group/）")
		}
	}

	// ③ /group/ 带合法头+标记 → 仍静默（内部自拉不回归）。
	if accessLogged(t, func(r *http.Request) {
		markHeader(r)
		r.Header.Set("X-API-Key", key)
	}) {
		t.Fatal("/group/ 头凭据内部自拉应仍静默")
	}
}

// TestSilentLoggerRejectsAPIKeyWhenNoSubscriptionKey 锁定「不回退」语义：
// 订阅凭据未配置时，拿 api-key 不再获得静默权限。
//
// 【安全修复 2026-12-13】此前未配 subscription-key 时内部自拉注入的是 api-key，
// 静默判据必须认它，否则日志被内部请求刷屏。现在订阅凭据由
// App.ensureCredentials 自动生成，回退通道已删除：api-key 不再是订阅凭据，
// 也没有资格获得日志豁免权。
func TestSilentLoggerRejectsAPIKeyWhenNoSubscriptionKey(t *testing.T) {
	const apiKey = "admin-only-key"
	withCreds(t, apiKey, "")

	if !accessLogged(t, func(r *http.Request) {
		markHeader(r)
		r.Header.Set("X-API-Key", apiKey)
	}) {
		t.Fatal("未配置订阅凭据时，管理凭据不应获得静默权限")
	}
}

// TestSilentLoggerIgnoresAPIKeyWhenSubscriptionKeySet 锁定凭据分离后的边界。
//
// 配了 subscription-key 后，api-key 是更高权限的管理凭据，但内部自拉注入的是
// subscription-key（fetch.go 用的就是 SubscriptionToken()）。因此拿 api-key
// 静默不属于内部调用路径 —— 即便管理凭据外泄，也不会顺带获得隐藏流量的能力。
func TestSilentLoggerIgnoresAPIKeyWhenSubscriptionKeySet(t *testing.T) {
	withCreds(t, "admin-only-key", "sub-token-xyz")

	if !accessLogged(t, func(r *http.Request) {
		markHeader(r)
		r.Header.Set("X-API-Key", "admin-only-key")
	}) {
		t.Fatal("配置了 subscription-key 后，管理凭据不应获得静默权限")
	}
}

// TestSilentLoggerEmptyConfigNeverSilences 是失败关闭（fail-closed）断言。
//
// 凭据未加载时必须一律记日志。若退化成「空期望值匹配空请求值」，
// 任何不带凭据的请求都会静默，等于把审计链整体关掉。
func TestSilentLoggerEmptyConfigNeverSilences(t *testing.T) {
	withCreds(t, "", "")

	if !accessLogged(t, markHeader) {
		t.Fatal("凭据为空时静默了请求，应失败关闭（一律记日志）")
	}
}

// TestSilentLoggerUnmarkedAlwaysLogged 确保凭据不能替代标记 ——
// 否则任何带凭据的正常访问都不留痕。
func TestSilentLoggerUnmarkedAlwaysLogged(t *testing.T) {
	const key = "sub-token-xyz"
	withCreds(t, "admin-key-abc", key)

	if !accessLogged(t, func(r *http.Request) {
		r.Header.Set("X-API-Key", key)
	}) {
		t.Fatal("无静默标记的请求不该被静默，即使携带凭据")
	}
}

// TestSilentLoggerRejectsBearerLookalike 守住凭据解析边界：
// 以 bearer 开头的垃圾串不能被当成有效凭据。
func TestSilentLoggerRejectsBearerLookalike(t *testing.T) {
	const key = "sub-token-xyz"
	withCreds(t, "admin-key-abc", key)

	if !accessLogged(t, func(r *http.Request) {
		markHeader(r)
		r.Header.Set("Authorization", "bearerx"+key)
	}) {
		t.Fatal("非 Bearer 格式的头被当成了有效凭据")
	}
}
