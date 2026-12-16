package platform

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// 1: google 回退生产端点常量必须为 https。
// 注：不要求改 helper 的 scheme 校验——checkGoogleEndpoint/checkCFEndpoint
// 仍接受调用方传入的 http 地址（httptest 回环样本需要），这里只锁
// 生产端点常量 cfGenerate204URL 与 google.go 回退字面量，勿新增明文生产路径。
func TestGoogleFallbackUsesHTTPS(t *testing.T) {
	if cfGenerate204URL != "https://cp.cloudflare.com/generate_204" {
		t.Fatalf("cfGenerate204URL=%q, want https endpoint", cfGenerate204URL)
	}
	src, err := os.ReadFile("google.go")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(src), "http://cp.cloudflare.com") {
		t.Fatal("google.go 仍引用明文 http://cp.cloudflare.com/generate_204")
	}
}

// 2b(复验): 落在允许 host 的 /consent 页（GDPR 同意页重定向）同样不得解析 GL，
// 返回无结论 ""（不是 CN——consent 不是地区封锁证据）。
func TestCheckYoutubeConsentLandingNoConclusion(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "consent") {
			_, _ = io.WriteString(w, `<html>"INNERTUBE_CONTEXT_GL":"US"</html>`)
			return
		}
		http.Redirect(w, r, "/consent?continue=https://www.youtube.com/", http.StatusFound)
	}))
	defer srv.Close()
	withURL(t, &youtubeURL, srv.URL+"/premium")

	got, err := CheckYoutube(context.Background(), newTestClient())
	if err != nil {
		t.Fatalf("consent 落地不应回错误: %v", err)
	}
	if got != "" {
		t.Fatalf("consent 落地应无结论 \"\"（不得取 GL、不得误判 CN）, got=%q", got)
	}
}

// 2: 跟随重定向落到 /sorry 时不得从正文取假地区。
func TestCheckYoutubeSorryLandingNotUS(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/sorry" || strings.Contains(r.URL.Path, "sorry") {
			_, _ = io.WriteString(w, `<html>"INNERTUBE_CONTEXT_GL":"US"</html>`)
			return
		}
		http.Redirect(w, r, "/sorry", http.StatusFound)
	}))
	defer srv.Close()
	withURL(t, &youtubeURL, srv.URL+"/premium")

	got, err := CheckYoutube(context.Background(), newTestClient())
	if err != nil {
		t.Fatalf("sorry 落地不应回错误: %v", err)
	}
	if got == "US" {
		t.Fatalf("sorry 落地被判 US（假地区），got=%q", got)
	}
}

// 3a: 封锁新句式（旧 marker 集合未覆盖）必须判 false。
func TestCheckNetflixNewBlockPhrasesFailClosed(t *testing.T) {
	phrases := []string{
		"This title isn't available in your country right now.",
		"This title is unavailable in this country.",
		"Sorry, this title is not available in your country.",
	}
	for _, phrase := range phrases {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `<html><title>Some Title</title><body>`+phrase+`</body></html>`)
		}))
		withURL(t, &netflixTitleURL, srv.URL+netflixTitlePath)

		got, err := CheckNetflix(context.Background(), newTestClient())
		srv.Close()
		if err != nil {
			t.Fatalf("%q: err=%v", phrase, err)
		}
		if got {
			t.Fatalf("%q: 封锁页被判解锁", phrase)
		}
	}
}

// 3b: 片名 ID 后缀变体不得靠子串包含蒙混过关；精确 ID + og:title 正常页判 true。
func TestCheckNetflixExactTitleID(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `<html><head><meta property="og:title" content="Stranger Things"></head></html>`)
	}))
	defer srv.Close()

	withURL(t, &netflixTitleURL, srv.URL+"/title/812807923")
	got, err := CheckNetflix(context.Background(), newTestClient())
	if err != nil || got {
		t.Fatalf("ID 后缀变体应判 false, got=%v err=%v", got, err)
	}

	withURL(t, &netflixTitleURL, srv.URL+"/gb-en/title/81280792")
	got, err = CheckNetflix(context.Background(), newTestClient())
	if err != nil || !got {
		t.Fatalf("语言前缀+精确ID+og:title 应判 true, got=%v err=%v", got, err)
	}
}

// 3d(复验): 仅含 <h1> 无 og:title/Watch 证据不得单独通过——普通首页/提示页
// 同样有 h1，h1 单独作正向证据等于后门；Watch 片名页须判 true。
// 另补字面 812807920 变体断言（与 812807923 同型：整段须逐字相等）。
func TestCheckNetflixH1AloneNotUnlocked(t *testing.T) {
	h1Only := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `<html><body><h1>Welcome</h1><p>Browse titles</p></body></html>`)
	}))
	defer h1Only.Close()
	withURL(t, &netflixTitleURL, h1Only.URL+netflixTitlePath)
	got, err := CheckNetflix(context.Background(), newTestClient())
	if err != nil || got {
		t.Fatalf("仅 h1 无 og/Watch 应 false（h1 不得单独通过）, got=%v err=%v", got, err)
	}

	watch := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `<html><head><title>Watch Stranger Things | Netflix</title></head><body><h1>Stranger Things</h1></body></html>`)
	}))
	defer watch.Close()
	withURL(t, &netflixTitleURL, watch.URL+netflixTitlePath)
	got, err = CheckNetflix(context.Background(), newTestClient())
	if err != nil || !got {
		t.Fatalf("Watch 片名页应 true, got=%v err=%v", got, err)
	}

	withURL(t, &netflixTitleURL, watch.URL+"/title/812807920")
	got, err = CheckNetflix(context.Background(), newTestClient())
	if err != nil || got {
		t.Fatalf("字面 812807920（末位 0 变体）应 false, got=%v err=%v", got, err)
	}
}

// 3c: 无任何正向证据（仅非空正文）必须 fail-closed；旧实现默认 true。
func TestCheckNetflixNoPositiveEvidenceFailClosed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `<html><body>some random non-empty body text</body></html>`)
	}))
	defer srv.Close()
	withURL(t, &netflixTitleURL, srv.URL+netflixTitlePath)

	got, err := CheckNetflix(context.Background(), newTestClient())
	if err != nil || got {
		t.Fatalf("无正向证据应 fail-closed=false, got=%v err=%v", got, err)
	}
}

// 4a: 100KB 后 reset（>0 但 <128KiB）不得整批弃，按实测计速。
func TestCheckSpeedPartialBelow128KiBKept(t *testing.T) {
	const payload = 100 << 10
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(4*payload))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(make([]byte, payload))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		hj, ok := w.(http.Hijacker)
		if !ok {
			return
		}
		conn, _, err := hj.Hijack()
		if err == nil {
			_ = conn.Close()
		}
	}))
	defer srv.Close()

	speed, bytes, err := CheckSpeed(context.Background(), newTestClient(), nil, srv.URL, 5, 0)
	if err != nil {
		t.Fatalf("100KB 后 reset 应保留计速: %v", err)
	}
	if speed <= 0 || bytes <= 0 {
		t.Fatalf("speed=%d bytes=%d, want both > 0", speed, bytes)
	}
}

// 4b: random 首源 403、次源 200 → 换源通过；全零字节 → fail。
func TestCheckSpeedRetriesDifferentSource(t *testing.T) {
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer bad.Close()
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(make([]byte, 256<<10))
	}))
	defer good.Close()
	zero := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer zero.Close()

	orig := testURLs
	defer func() { testURLs = orig }()

	testURLs = []string{bad.URL, good.URL}
	speed, _, err := CheckSpeed(context.Background(), newTestClient(), nil, "random", 5, 0)
	if err != nil || speed <= 0 {
		t.Fatalf("首源403次源200应通过: speed=%d err=%v", speed, err)
	}

	testURLs = []string{zero.URL}
	_, _, err = CheckSpeed(context.Background(), newTestClient(), nil, "random", 5, 0)
	if err == nil {
		t.Fatal("全零字节应 fail")
	}
}

// 5: CF trace 格式加固——fl/ts 至少其一存在才放行（与现行代码注释一致：
// 真 trace 恒同时有 fl 与 ts，实现只要求「至少一」以容忍截断/变体）；
// 两者皆缺或 ip 非法返回空，真样本返回 HK。
// （本测试在驱动FetchCFTraceFakeTrace函数 内部联动修复。）
func TestFetchCFTraceFormatValidation(t *testing.T) {
	mk := func(body string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, body)
		}))
	}
	cases := []struct {
		name string
		body string
		loc  string
		ip   string
	}{
		{"缺fl和ts皆无", "loc=HK\nip=203.0.113.9\n", "", ""},
		{"仅fl无ts放行(至少其一)", "fl=abc\nloc=HK\nip=203.0.113.9\n", "HK", "203.0.113.9"},
		{"仅ts无fl放行(至少其一)", "ts=1700000000\nloc=HK\nip=203.0.113.9\n", "HK", "203.0.113.9"},
		{"ip非法", "fl=x\nloc=HK\nip=garbage\n", "", ""},
		{"loc小写非法", "fl=x\nloc=hk\nip=203.0.113.9\n", "", ""},
		{"真trace", "fl=abc\nip=203.0.113.9\nts=1700000000\nloc=HK\n", "HK", "203.0.113.9"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := mk(tc.body)
			defer srv.Close()
			loc, ip := FetchCFTrace(newTestClient(), context.Background(), srv.URL)
			if loc != tc.loc || ip != tc.ip {
				t.Fatalf("loc=%q ip=%q, want %q/%q", loc, ip, tc.loc, tc.ip)
			}
		})
	}
}

// 7: Retry-After 解析（秒与 HTTP-date 两形态）与 typed error 携带。
func TestParseRetryAfter(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	if d := parseRetryAfter("120", now); d != 120*time.Second {
		t.Fatalf("秒形态: %v, want 120s", d)
	}
	future := now.Add(90 * time.Second).Format(http.TimeFormat)
	if d := parseRetryAfter(future, now); d < 89*time.Second || d > 90*time.Second {
		t.Fatalf("HTTP-date 形态: %v, want ~90s", d)
	}
	if d := parseRetryAfter(now.Add(-time.Minute).Format(http.TimeFormat), now); d != 0 {
		t.Fatalf("过去日期应为 0, got %v", d)
	}
	if d := parseRetryAfter("garbage", now); d != 0 {
		t.Fatalf("非法值应为 0, got %v", d)
	}
}

func TestRetryableErrorCarriesRetryAfter(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "45")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()
	withURL(t, &openaiCookiesURL, srv.URL)
	withURL(t, &openaiClientURL, srv.URL)

	_, err := CheckCookies(context.Background(), newTestClient())
	if !errors.Is(err, ErrRetryableStatus) {
		t.Fatalf("应裹 ErrRetryableStatus 哨兵: %v", err)
	}
	if d := RetryAfterFromError(err); d != 45*time.Second {
		t.Fatalf("RetryAfter=%v, want 45s (err=%v)", d, err)
	}
}
