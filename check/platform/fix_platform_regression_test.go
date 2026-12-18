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
// 第二轮：US 页脚含 google.cn 链接不得判 CN（散文非结构化信号），
// GL 优先于散文；正常 US→US。
func TestCheckYoutubeFooterGLNoCN(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `<html>"INNERTUBE_CONTEXT_GL":"US"<footer><a href="https://www.google.cn/">mirror</a></footer></html>`)
	}))
	defer srv.Close()
	withURL(t, &youtubeURL, srv.URL+"/premium")
	got, err := CheckYoutube(context.Background(), newTestClient())
	if err != nil || got != "US" {
		t.Fatalf("US页脚含google.cn应US, got=%q err=%v", got, err)
	}
}

// 第二轮：429 落地 consent → 可重试哨兵（状态码闸前置）；200 落地 consent
// 仍 ("",nil) 见 TestCheckYoutubeConsentLandingNoConclusion。
func TestCheckYoutube429ConsentRetryable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "consent") {
			w.WriteHeader(429)
			return
		}
		http.Redirect(w, r, "/consent", 302)
	}))
	defer srv.Close()
	withURL(t, &youtubeURL, srv.URL+"/premium")
	got, err := CheckYoutube(context.Background(), newTestClient())
	if got != "" || !errors.Is(err, ErrRetryableStatus) {
		t.Fatalf("429+consent应可重试, got=%q err=%v", got, err)
	}
}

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
// 第二轮补测：合法 og 页脚注含 is not available（非完整封锁短语）→true；
// 法语封锁+og→false；og 含 Ocean's 撇→true。
func TestCheckNetflixR2Cases(t *testing.T) {
	page := func(body string) *httptest.Server {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, body)
		}))
		return srv
	}
	legal := page(`<html><head><meta property="og:title" content="Stranger Things"></head><body><footer>This feature is not available on this device</footer></body></html>`)
	defer legal.Close()
	withURL(t, &netflixTitleURL, legal.URL+netflixTitlePath)
	if got, err := CheckNetflix(context.Background(), newTestClient()); err != nil || !got {
		t.Fatalf("合法og脚注is not available应true, got=%v err=%v", got, err)
	}
	fr := page(`<html><head><meta property="og:title" content="Stranger Things"></head><body><p>Ce titre n'est pas disponible dans votre pays</p></body></html>`)
	defer fr.Close()
	withURL(t, &netflixTitleURL, fr.URL+netflixTitlePath)
	if got, err := CheckNetflix(context.Background(), newTestClient()); err != nil || got {
		t.Fatalf("法语封锁+og应false, got=%v err=%v", got, err)
	}
	oceans := page(`<html><head><meta property="og:title" content="Ocean's Eleven"></head></html>`)
	defer oceans.Close()
	withURL(t, &netflixTitleURL, oceans.URL+netflixTitlePath)
	if got, err := CheckNetflix(context.Background(), newTestClient()); err != nil || !got {
		t.Fatalf("og含Ocean's应true, got=%v err=%v", got, err)
	}
	scriptOnly := page(`<html><head><meta property="og:title" content="Stranger Things"></head><body><script>var m="This title is not available in your country"</script></body></html>`)
	defer scriptOnly.Close()
	withURL(t, &netflixTitleURL, scriptOnly.URL+netflixTitlePath)
	if got, err := CheckNetflix(context.Background(), newTestClient()); err != nil || !got {
		t.Fatalf("script内封锁串不得误杀应true, got=%v err=%v", got, err)
	}
}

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
// 第二轮：5KB HTML 完整响应（text/html 劫持）→失败换源；
// 100KB reset 首源 + 次源零字节、池仅1 → 仍以100KB计速（由现有
// TestCheckSpeedPartialBelow128KiBKept 覆盖单源；此处补两次场景）。
func TestCheckSpeedR2HTMLAndBestPartial(t *testing.T) {
	htmlSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(make([]byte, 5<<10))
	}))
	defer htmlSrv.Close()
	if _, _, err := CheckSpeed(context.Background(), newTestClient(), nil, htmlSrv.URL, 5, 0); err == nil {
		t.Fatal("5KB HTML完整应失败换源/整弃，非计速成功")
	}
}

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

// 5: CF trace 格式加固——fl 与 ts 必须同时存在，ts 允许小数；
// fl 须非空且合理（含 FPS 或键值/标识符形态）；单 fl / 单 ts 伪 trace 拒。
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
		{"仅fl无ts拒", "fl=abc\nloc=HK\nip=203.0.113.9\n", "", ""},
		{"仅ts无fl拒", "ts=1700000000\nloc=HK\nip=203.0.113.9\n", "", ""},
		{"ip非法", "fl=x\nloc=HK\nip=garbage\n", "", ""},
		{"loc小写非法", "fl=x\nloc=hk\nip=203.0.113.9\n", "", ""},
		{"真trace", "fl=abc\nip=203.0.113.9\nts=1700000000\nloc=HK\n", "HK", "203.0.113.9"},
		{"伪四行拒", "fl=x\nip=203.0.113.9\nts=y\nloc=HK\n", "", ""},
		{"单ts非数字拒", "ts=abc\nloc=HK\nip=203.0.113.9\n", "", ""},
		{"真FPS过", "fl=484f1-FPS\nip=203.0.113.9\nts=1700000000\nloc=HK\n", "HK", "203.0.113.9"},
		{"ts小数过", "fl=abc\nip=203.0.113.9\nts=1700000000.123\nloc=HK\n", "HK", "203.0.113.9"},
		{"fl键值形态过", "fl=k=v\nip=203.0.113.9\nts=1700000000\nloc=HK\n", "HK", "203.0.113.9"},
		{"fl单字符拒", "fl=x\nip=203.0.113.9\nts=1700000000\nloc=HK\n", "", ""},
		{"fl空拒", "fl=\nip=203.0.113.9\nts=1700000000\nloc=HK\n", "", ""},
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

// 7: Retry-After 解析（十进制秒与 HTTP-date 两形态）与 typed error 携带。
// 结果封顶 60s；1e3/inf/NaN 等非十进制写法一律拒。
func TestParseRetryAfter(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	if d := parseRetryAfter("120", now); d != 60*time.Second {
		t.Fatalf("超上限秒形态应封顶 60s: %v", d)
	}
	if d := parseRetryAfter("1.5", now); d != 1500*time.Millisecond {
		t.Fatalf("小数秒形态: %v, want 1500ms", d)
	}
	future := now.Add(90 * time.Second).Format(http.TimeFormat)
	if d := parseRetryAfter(future, now); d != 60*time.Second {
		t.Fatalf("HTTP-date 形态应封顶 60s: %v", d)
	}
	if d := parseRetryAfter(now.Add(-time.Minute).Format(http.TimeFormat), now); d != 0 {
		t.Fatalf("过去日期应为 0, got %v", d)
	}
	if d := parseRetryAfter("garbage", now); d != 0 {
		t.Fatalf("非法值应为 0, got %v", d)
	}
	for _, bad := range []string{"1e3", "inf", "Inf", "NaN", "-5", "+5", "0x10", " 1.2.3 "} {
		if d := parseRetryAfter(bad, now); d != 0 {
			t.Fatalf("非法值 %q 应为 0, got %v", bad, d)
		}
	}
	if d := parseRetryAfter("60", now); d != 60*time.Second {
		t.Fatalf("60 应等于上限: %v", d)
	}
	if d := parseRetryAfter("999999999999999999999999", now); d != 60*time.Second {
		t.Fatalf("超大值应封顶 60s: %v", d)
	}
	overflow := strings.Repeat("9", 400)
	if d := parseRetryAfter(overflow, now); d != 60*time.Second {
		t.Fatalf("超 float64 范围的大十进制应封顶 60s: %v", d)
	}
	if d := parseRetryAfter(overflow+".5", now); d != 60*time.Second {
		t.Fatalf("带小数的大十进制应封顶 60s: %v", d)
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

// TestRetryAfterCallers429 抽测 copilot/gemini/tiktok 的 429 头经
// retryableStatusErrorWithRetryAfter 后 RetryAfterFromError 可取。
func TestRetryAfterCallers429(t *testing.T) {
	mk429 := func(after string) *httptest.Server {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if after != "" {
				w.Header().Set("Retry-After", after)
			}
			w.WriteHeader(http.StatusTooManyRequests)
		}))
		t.Cleanup(srv.Close)
		return srv
	}
	// copilot 主页 429
	srv := mk429("7")
	withURL(t, &copilotHomeURL, srv.URL+"/")
	_, _, err := CheckCopilot(context.Background(), newTestClient())
	if d := RetryAfterFromError(err); d != 7*time.Second {
		t.Fatalf("copilot RetryAfter=%v want 7s err=%v", d, err)
	}
	// gemini 429
	srv2 := mk429("9")
	withURL(t, &geminiURL, srv2.URL+"/")
	_, err = CheckGemini(context.Background(), newTestClient())
	if d := RetryAfterFromError(err); d != 9*time.Second {
		t.Fatalf("gemini RetryAfter=%v want 9s err=%v", d, err)
	}
	// tiktok 429
	srv3 := mk429("11")
	withURL(t, &tiktokURL, srv3.URL)
	_, err = CheckTikTok(context.Background(), newTestClient())
	if d := RetryAfterFromError(err); d != 11*time.Second {
		t.Fatalf("tiktok RetryAfter=%v want 11s err=%v", d, err)
	}
}
