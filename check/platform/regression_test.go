package platform

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func newTestClient() *http.Client { return &http.Client{Timeout: 3 * time.Second} }

// withURL 临时替换包级端点变量，测试结束后还原。
func withURL(t *testing.T, target *string, value string) {
	t.Helper()
	orig := *target
	*target = value
	t.Cleanup(func() { *target = orig })
}

// ---------- check-platform-01 / 02：CF trace 竞速与端点数量 ----------

func cfTraceHandler(w http.ResponseWriter, r *http.Request) {
	if !strings.HasSuffix(r.URL.Path, "/cdn-cgi/trace") {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	_, _ = io.WriteString(w, "fl=abc\nip=203.0.113.9\nts=1700000000\nloc=HK\n")
}

// TestCFTraceWinnerDoesNotCancel 覆盖 check-platform-01。
//
// 缺陷本体是「胜出路径在返回前调用了 cancel」：resultChan 与 ctx.Done 同时就绪，
// select 随机选一条，已拿到的 loc/ip 会被丢掉。这里用计数版 cancel 直接断言
// 该调用不存在——不去赌 select 的随机性，所以对旧实现是确定性失败。
func TestCFTraceWinnerDoesNotCancel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(cfTraceHandler))
	defer srv.Close()

	orig := CfCdnApis
	CfCdnApis = []string{srv.URL}
	defer func() { CfCdnApis = orig }()

	ctx, realCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer realCancel()

	var cancelCalls int32
	cancel := func() {
		atomic.AddInt32(&cancelCalls, 1)
		realCancel()
	}

	loc, ip := FetchCFTraceFirstConcurrent(newTestClient(), ctx, cancel)
	if loc != "HK" || ip != "203.0.113.9" {
		t.Fatalf("竞速没有返回胜出端点结果: loc=%q ip=%q", loc, ip)
	}
	if n := atomic.LoadInt32(&cancelCalls); n != 0 {
		t.Fatalf("胜出路径在返回前调用了 cancel %d 次：resultChan 与 ctx.Done 会同时就绪，select 可能丢弃已拿到的结果", n)
	}
}

// TestCFTraceProbesAtLeastThreeEndpoints 覆盖 check-platform-02：端点被截成 1 路时，
// 三个端点不可能同时到达，并发首胜退化成单点抽签。
func TestCFTraceProbesAtLeastThreeEndpoints(t *testing.T) {
	var arrived int32
	var openOnce sync.Once
	barrier := make(chan struct{})
	gate := func() {
		if atomic.AddInt32(&arrived, 1) >= 3 {
			openOnce.Do(func() { close(barrier) })
		}
		select {
		case <-barrier:
		case <-time.After(1500 * time.Millisecond):
			// 凑不满 3 路：说明端点又被截断成单点抽签
		}
	}

	servers := make([]*httptest.Server, 3)
	for i := range servers {
		servers[i] = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gate()
			cfTraceHandler(w, r)
		}))
		defer servers[i].Close()
	}

	orig := CfCdnApis
	CfCdnApis = []string{servers[0].URL, servers[1].URL, servers[2].URL}
	defer func() { CfCdnApis = orig }()

	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	loc, ip := FetchCFTraceFirstConcurrent(newTestClient(), ctx, cancel)
	if loc == "" || ip == "" {
		t.Fatalf("并发首胜没有拿到结果: loc=%q ip=%q", loc, ip)
	}
	if got := atomic.LoadInt32(&arrived); got < 3 {
		t.Fatalf("只探测了 %d 个端点，并发首胜仍然退化", got)
	}
}

// ---------- check-platform-06 / 07：ctx 收窄 ----------

func blockingHandler(w http.ResponseWriter, r *http.Request) {
	<-r.Context().Done()
}

// TestCheckCFEndpointHonorsCallerCtx 覆盖 check-platform-06：旧实现自建
// context.Background() + 3s，调用方取消后仍跑满固定超时。
func TestCheckCFEndpointHonorsCallerCtx(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(blockingHandler))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(120 * time.Millisecond)
		cancel()
	}()

	start := time.Now()
	ok, err := checkCFEndpoint(ctx, newTestClient(), srv.URL+"/generate_204")
	elapsed := time.Since(start)

	if ok {
		t.Fatal("阻塞端点不应判为可达")
	}
	if err == nil {
		t.Fatal("调用方取消必须带出错误")
	}
	if elapsed > 2*time.Second {
		t.Fatalf("取消没有收敛，耗时 %v（旧实现会跑满 3s 固定超时）", elapsed)
	}
}

// TestGetCFTraceHonorsCallerCtx 覆盖 check-platform-07：trace 预算必须叠在调用方 ctx 上。
func TestGetCFTraceHonorsCallerCtx(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(blockingHandler))
	defer srv.Close()

	orig := CfCdnApis
	CfCdnApis = []string{srv.URL}
	defer func() { CfCdnApis = orig }()

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	start := time.Now()
	loc, ip := getCFTrace(ctx, newTestClient())
	elapsed := time.Since(start)
	if loc != "" || ip != "" {
		t.Fatalf("阻塞端点不应返回结果: loc=%q ip=%q", loc, ip)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("父 ctx 取消没有让 trace 收敛，耗时 %v", elapsed)
	}
}

// ---------- check-platform-03 / 05：OpenAI 状态码与正文语义 ----------

func TestCheckOpenAIClientStatusGate(t *testing.T) {
	cases := []struct {
		name    string
		status  int
		body    string
		wantOK  bool
		wantErr bool
	}{
		{"403 挑战页", 403, "<html>Just a moment...</html>", false, false},
		{"429 限流页", 429, "Too Many Requests", false, true},
		{"502 上游错误页", 502, "<html>Bad Gateway</html>", false, true},
		// r8checkplat-9 后口径：裸 {"ok":true} 无 status 等正向字段证据，
		// fail-closed 判 false（旧子串黑名单会判 true）。
		{"200 正常 JSON", 200, `{"status":"ok"}`, true, false},
		{"200 status normal", 200, `{"status":"normal"}`, true, false},
		{"200 裸 ok 无正向证据", 200, `{"ok":true}`, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer srv.Close()
			withURL(t, &openaiClientURL, srv.URL)

			ok, err := CheckClient(context.Background(), newTestClient())
			if ok != tc.wantOK {
				t.Fatalf("ok=%v, want %v", ok, tc.wantOK)
			}
			if (err != nil) != tc.wantErr {
				t.Fatalf("err=%v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}

func TestCheckOpenAICookiesBodySemantics(t *testing.T) {
	cases := []struct {
		name    string
		status  int
		body    string
		wantOK  bool
		wantErr bool
	}{
		// 缺键 fail-closed（checkplat-01）：无任何支持证据时一律判 false，不再默认放行。
		{"200 缺键空对象", 200, `{}`, false, false},
		{"200 缺键其他字段", 200, `{"other":true}`, false, false},
		{"200 consent false", 200, `{"cookie_consent_required":false}`, true, false},
		{"200 consent true", 200, `{"cookie_consent_required":true}`, false, false},
		{"200 挑战页", 200, "<html>Checking your browser</html>", false, false},
		{"403 地区拒绝", 403, "<html>unsupported region</html>", false, false},
		{"502 上游错误", 502, "bad gateway", false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer srv.Close()
			withURL(t, &openaiCookiesURL, srv.URL)

			ok, err := CheckCookies(context.Background(), newTestClient())
			if ok != tc.wantOK {
				t.Fatalf("ok=%v, want %v", ok, tc.wantOK)
			}
			if (err != nil) != tc.wantErr {
				t.Fatalf("err=%v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}

// ---------- check-platform-09：Netflix 200 提示页 ----------

func TestCheckNetflixDetectsGeoBlockPage(t *testing.T) {
	cases := []struct {
		name       string
		status     int
		redirectTo string
		body       string
		want       bool
	}{
		{"200 地区提示页", 200, "", "<html><h1>Not available in your region</h1></html>", false},
		{"200 正常片名页", 200, "", "<html><head><title>Watch Stranger Things | Netflix</title></head><body><h1>Stranger Things</h1></body></html>", true},
		{"200 被踢回首页", 200, "/browse", "<html>home</html>", false},
		{"200 空正文", 200, "", "", false},
		{"200 封锁语变体", 200, "", "<html><h1>Your country does not support this title</h1></html>", false},
		{"404", 404, "", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == netflixTitlePath && tc.redirectTo != "" {
					http.Redirect(w, r, tc.redirectTo, http.StatusFound)
					return
				}
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer srv.Close()
			withURL(t, &netflixTitleURL, srv.URL+netflixTitlePath)

			got, err := CheckNetflix(context.Background(), newTestClient())
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

// ---------- check-platform-10：YouTube 错误页 ----------

func TestCheckYoutubeRejectsErrorPages(t *testing.T) {
	cases := []struct {
		name       string
		status     int
		body       string
		want       string
		wantErrNil bool
	}{
		// checkplat-09：429 回可重试哨兵（不再 ("",nil)）；403 仍 ("",nil) 无结论。
		{"429 限流页", 429, "Too Many Requests", "", false},
		{"429 带残留片段的限流页", 429, `"INNERTUBE_CONTEXT_GL":"US"`, "", false},
		{"403 挑战页", 403, "<html>challenge</html>", "", true},
		{"200 正常地区", 200, `"INNERTUBE_CONTEXT_GL":"US"`, "US", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer srv.Close()
			withURL(t, &youtubeURL, srv.URL)

			got, err := CheckYoutube(context.Background(), newTestClient())
			if tc.wantErrNil && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !tc.wantErrNil && !errors.Is(err, ErrRetryableStatus) {
				t.Fatalf("429 应回 ErrRetryableStatus，实际 err=%v", err)
			}
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

// ---------- check-platform-04 / 11：测速 ----------

func TestCheckSpeedRandomIsExactMatch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(make([]byte, 256<<10))
	}))
	defer srv.Close()

	orig := testURLs
	defer func() { testURLs = orig }()

	// 池里先放一个必然连接失败的地址：旧实现按子串匹配，会把自定义地址替换成它。
	testURLs = []string{"http://127.0.0.1:1/never"}
	speed, _, err := CheckSpeed(context.Background(), newTestClient(), nil, srv.URL+"/random/1MB.bin", 5, 0)
	if err != nil {
		t.Fatalf("自定义地址含 random 时不应被替换成随机池: %v", err)
	}
	if speed <= 0 {
		t.Fatalf("speed=%d, want > 0", speed)
	}

	// 裸 random 仍然走随机池
	testURLs = []string{srv.URL + "/pool.bin"}
	speed, _, err = CheckSpeed(context.Background(), newTestClient(), nil, "random", 5, 0)
	if err != nil || speed <= 0 {
		t.Fatalf("random 未走随机池: speed=%d err=%v", speed, err)
	}

	// 随机池为空 + 裸 random：跳过测速，而不是把字面量 random 当 URL 发出去
	testURLs = nil
	got, bytes, err := CheckSpeed(context.Background(), newTestClient(), nil, "random", 5, 0)
	if err != nil || got != 0 || bytes != 0 {
		t.Fatalf("随机池为空应跳过测速: speed=%d bytes=%d err=%v", got, bytes, err)
	}
}

func TestCheckSpeedKeepsBytesAfterMidTransferReset(t *testing.T) {
	const payload = 256 << 10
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
		t.Fatalf("中途断开且已读 %d 字节，不应整体判失败: %v", payload, err)
	}
	if speed <= 0 || bytes <= 0 {
		t.Fatalf("speed=%d bytes=%d, want both > 0", speed, bytes)
	}
}

// ---------- check-platform-12：IP 风险按字段名解析 ----------

func TestCheckIPRiskParsesByFieldName(t *testing.T) {
	const normal = "IP Fraud Risk API\n{\n  \"ip\": \"203.0.113.9\",\n  \"proxy\": false,\n  \"score\": \"82\",\n  \"status\": \"high\"\n}"
	const misaligned = "IP Fraud Risk API\n\n\n\n{\n  \"score\": \"82\",\n  \"status\": \"high\"\n}"

	cases := []struct {
		name    string
		status  int
		body    string
		want    string
		wantErr bool
	}{
		{"正常页面", 200, normal, "82%", false},
		{"多一行空行打乱行号", 200, misaligned, "82%", false},
		{"非 200", 503, "", "", true},
		{"字段缺失", 200, "IP Fraud Risk API\n<html>maintenance</html>", "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer srv.Close()
			withURL(t, &ipRiskURL, srv.URL)

			got, err := CheckIPRisk(context.Background(), newTestClient(), "203.0.113.9")
			if (err != nil) != tc.wantErr {
				t.Fatalf("err=%v, wantErr %v", err, tc.wantErr)
			}
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

// ---------- check-platform-13：TikTok 正则预编译 ----------

func TestParseTikTokRegion(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{"标准片段", `{"region":"JP","x":1}`, "JP"},
		{"冒号后带空格", `"region": "SG"`, "SG"},
		{"无匹配", `{"foo":"bar"}`, ""},
		{"小写不匹配", `"region":"jp"`, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := parseTikTokRegion([]byte(tc.body)); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

// ---------- check-platform-08：Gemini 451 哨兵 ----------

func TestCheckGeminiRegionBlockSentinel(t *testing.T) {
	cases := []struct {
		name      string
		status    int
		wantBlock bool
	}{
		{"451 法律封锁", http.StatusUnavailableForLegalReasons, true},
		{"403 风控", http.StatusForbidden, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
			}))
			defer srv.Close()
			withURL(t, &geminiURL, srv.URL+"/")

			_, err := CheckGemini(context.Background(), newTestClient())
			if gotBlock := errors.Is(err, ErrGeminiRegionBlocked); gotBlock != tc.wantBlock {
				t.Fatalf("ErrGeminiRegionBlocked=%v, want %v (err=%v)", gotBlock, tc.wantBlock, err)
			}
		})
	}
}

// ---------- check-platform-N1：X 真探测 ----------

func TestCheckXStatusSemantics(t *testing.T) {
	cases := []struct {
		name    string
		status  int
		body    string
		wantOK  bool
		wantErr bool
	}{
		{"200 guest token", 200, `{"guest_token":"1"}`, true, false},
		// checkplat-04：2xx 只是前置，读不到非空 guest_token 不算可用。
		{"200 空 token", 200, `{"guest_token":""}`, false, false},
		{"200 空白 token", 200, `{"guest_token":"  "}`, false, false},
		{"200 无 token 字段", 200, `{}`, false, false},
		{"403 地区封锁", 403, `{"guest_token":"1"}`, false, false},
		{"429 限流", 429, `{"guest_token":"1"}`, false, true},
		{"500 上游", 500, `{"guest_token":"1"}`, false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer srv.Close()
			withURL(t, &xProbeURL, srv.URL)

			ok, err := CheckX(context.Background(), newTestClient())
			if ok != tc.wantOK {
				t.Fatalf("ok=%v, want %v", ok, tc.wantOK)
			}
			if (err != nil) != tc.wantErr {
				t.Fatalf("err=%v, wantErr %v", err, tc.wantErr)
			}
			if tc.wantErr && !errors.Is(err, ErrRetryableStatus) {
				t.Fatalf("err=%v, want errors.Is ErrRetryableStatus", err)
			}
		})
	}
}

// TestRetryableStatusSentinel 覆盖 checkplat-09：仅 429/5xx 回哨兵，403 等确定性仍 (false, nil)。
func TestRetryableStatusSentinel(t *testing.T) {
	assertRetryable := func(name string, err error, want bool) {
		t.Helper()
		if got := errors.Is(err, ErrRetryableStatus); got != want {
			t.Fatalf("%s: errors.Is(ErrRetryableStatus)=%v, want %v (err=%v)", name, got, want, err)
		}
	}

	// OpenAI cookies 502 / 403
	for _, tc := range []struct {
		status int
		want   bool
	}{{502, true}, {403, false}, {429, true}} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
			_, _ = io.WriteString(w, "x")
		}))
		defer srv.Close()
		withURL(t, &openaiCookiesURL, srv.URL)
		_, err := CheckCookies(context.Background(), newTestClient())
		assertRetryable("cookies", err, tc.want)
	}

	// Netflix 429 / 403
	for _, tc := range []struct {
		status int
		want   bool
	}{{429, true}, {500, true}, {403, false}} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
		}))
		defer srv.Close()
		withURL(t, &netflixTitleURL, srv.URL+netflixTitlePath)
		_, err := CheckNetflix(context.Background(), newTestClient())
		assertRetryable("netflix", err, tc.want)
		if !tc.want && err != nil {
			t.Fatalf("netflix %d 应 (false,nil)，实际 err=%v", tc.status, err)
		}
	}

	// YouTube 429 / 403
	for _, tc := range []struct {
		status int
		want   bool
	}{{429, true}, {403, false}} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
		}))
		defer srv.Close()
		withURL(t, &youtubeURL, srv.URL)
		_, err := CheckYoutube(context.Background(), newTestClient())
		assertRetryable("youtube", err, tc.want)
		if !tc.want && err != nil {
			t.Fatalf("youtube %d 应 (\"\",nil)，实际 err=%v", tc.status, err)
		}
	}

	// TikTok 429 / 403
	for _, tc := range []struct {
		status int
		want   bool
	}{{429, true}, {403, false}, {502, true}} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
		}))
		defer srv.Close()
		withURL(t, &tiktokURL, srv.URL)
		_, err := CheckTikTok(context.Background(), newTestClient())
		assertRetryable("tiktok", err, tc.want)
		if !tc.want && err != nil {
			t.Fatalf("tiktok %d 应 (\"\",nil)，实际 err=%v", tc.status, err)
		}
	}
}
