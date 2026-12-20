package platform

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// ---------- checkplat-10：google chunked 劫持页 ----------

// TestCheckGoogleEndpointRejectsChunkedHijack 覆盖 checkplat-10：
// 旧实现看 ContentLength，chunked 劫持页（ContentLength=-1）被无条件放行。
// 新实现限量读体前 1KB，字节数为 0 才判空体成功。
func TestCheckGoogleEndpointRejectsChunkedHijack(t *testing.T) {
	cases := []struct {
		name string
		body string
		want bool
	}{
		{"真空体 204", "", true},
		{"chunked 劫持页正文", "<html>流量耗尽提示页</html>", false},
		{"1KB 内才出现的正文", strings.Repeat("x", 1024), false},
		{"正文在 1KB 之后", strings.Repeat("x", 1025), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				// 不写 Content-Length，Flush 强迫 chunked 传输（ContentLength=-1）
				w.WriteHeader(http.StatusOK)
				if tc.body != "" {
					_, _ = io.WriteString(w, tc.body)
				}
				if f, ok := w.(http.Flusher); ok {
					f.Flush()
				}
			}))
			defer srv.Close()

			got, err := checkGoogleEndpoint(newTestClient(), context.Background(), srv.URL)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %v, want %v（chunked 正文必须判劫持，不得因 ContentLength==-1 放行）", got, tc.want)
			}
		})
	}
}

// ---------- checkplat-12：Disney 三步口径统一 ----------

// TestCheckDisneySentinelSemantics 覆盖 checkplat-12：
// 确定性畸形响应（缺 assertion/refresh_token/extensions、风控维护 JSON）
// 统一 (false, nil)；暂时性上游错（429/5xx）回带 ErrRetryableStatus 的 err。
func TestCheckDisneySentinelSemantics(t *testing.T) {
	cases := []struct {
		name        string
		devicesBody string
		devicesCode int
		wantOK      bool
		wantRetry   bool
	}{
		{"缺 assertion", `{}`, 200, false, false},
		{"畸形 JSON", `not-json`, 200, false, false},
		{"风控维护 JSON", `{"error":"service unavailable"}`, 200, false, false},
		{"上游 429", ``, 429, false, true},
		{"上游 502", ``, 502, false, true},
		{"确定性 403", ``, 403, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.devicesCode)
				_, _ = io.WriteString(w, tc.devicesBody)
			}))
			defer srv.Close()
			withURL(t, &disneyDeviceURL, srv.URL+"/devices")

			got, err := CheckDisney(context.Background(), newTestClient())
			if got != tc.wantOK {
				t.Fatalf("got %v, want %v", got, tc.wantOK)
			}
			if tc.wantRetry {
				if !errors.Is(err, ErrRetryableStatus) {
					t.Fatalf("暂时性上游错应回 ErrRetryableStatus，实际 err=%v", err)
				}
			} else if err != nil {
				t.Fatalf("确定性畸形响应应 (false,nil)，实际 err=%v", err)
			}
		})
	}
}

// TestCheckDisneyTokenAndGraphQLOral 检查第二、三步畸形响应同样 (false,nil)。
func TestCheckDisneyTokenAndGraphQLMalformed(t *testing.T) {
	// 第二步缺 refresh_token → (false, nil)
	t.Run("第二步缺 refresh_token", func(t *testing.T) {
		mux := http.NewServeMux()
		mux.HandleFunc("/devices", func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"assertion":"tok"}`)
		})
		mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"error_description":"forbidden-location"}`)
		})
		srv := httptest.NewServer(mux)
		defer srv.Close()
		withURL(t, &disneyDeviceURL, srv.URL+"/devices")
		withURL(t, &disneyTokenURL, srv.URL+"/token")

		got, err := CheckDisney(context.Background(), newTestClient())
		if got || err != nil {
			t.Fatalf("应 (false,nil)，实际 got=%v err=%v", got, err)
		}
	})

	// 第三步缺 extensions → (false, nil)
	t.Run("第三步缺 extensions", func(t *testing.T) {
		mux := http.NewServeMux()
		mux.HandleFunc("/devices", func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"assertion":"tok"}`)
		})
		mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"refresh_token":"rt"}`)
		})
		mux.HandleFunc("/graphql", func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"data":{}}`)
		})
		srv := httptest.NewServer(mux)
		defer srv.Close()
		withURL(t, &disneyDeviceURL, srv.URL+"/devices")
		withURL(t, &disneyTokenURL, srv.URL+"/token")
		withURL(t, &disneyGraphQLURL, srv.URL+"/graphql")

		got, err := CheckDisney(context.Background(), newTestClient())
		if got || err != nil {
			t.Fatalf("应 (false,nil)，实际 got=%v err=%v", got, err)
		}
	})
}

// ---------- checkplat-08 / r8checkplat-7：204 只服务测活回退，CDN 判定只认 trace ----------

// TestCF204PrioritizesHTTPS 覆盖 checkplat-08 与 r8checkplat-7：
// 端点常量优先 https；明文 http 兜底已删。
// 该端点只服务 CheckAliveWithFallback 的连通性回退，不参与 CDN 判定：
// CDN 判定只认 https trace 拿到 loc/ip（见 TestCheckCloudflareRequiresTrace）。
func TestCF204PrioritizesHTTPS(t *testing.T) {
	if !strings.HasPrefix(cfGenerate204URL, "https://") {
		t.Fatalf("204 先验应优先 https，实际端点常量=%q", cfGenerate204URL)
	}
}

// TestCheckCloudflareRequiresTrace 覆盖 r8checkplat-7 与 204 预检删除后的语义：
// CDN 判定只认 https trace 拿到的 loc/ip，trace 全失败时必须返回 false。
// 同时断言 204 端点根本不会被请求：预检已删除，旧实现会先打一次 204，
// 因此这条断言对旧代码确定性失败，而不是无论实现如何都成立的空断言。
func TestCheckCloudflareRequiresTrace(t *testing.T) {
	var hits204 int32
	srv204 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits204, 1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv204.Close()
	withURL(t, &cfGenerate204URL, srv204.URL)

	orig := CfCdnApis
	CfCdnApis = []string{"http://127.0.0.1:1"}
	defer func() { CfCdnApis = orig }()

	ok, loc, ip := CheckCloudflareCtx(context.Background(), newTestClient())
	if ok || loc != "" || ip != "" {
		t.Fatalf("trace 无结果时不得放行，实际 ok=%v loc=%q ip=%q", ok, loc, ip)
	}
	if n := atomic.LoadInt32(&hits204); n != 0 {
		t.Fatalf("204 预检已删除，CheckCloudflareCtx 不应请求 %s（实际 %d 次）", cfGenerate204URL, n)
	}
}

// ---------- r8checkplat-1/2/3：429/5xx 裹 ErrRetryableStatus ----------

// serverFor 返回固定状态码的测试服务器。
func statusServer(t *testing.T, code int, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(code)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestCopilotRetryableSentinel 覆盖 r8checkplat-1：主页与 API 两步的
// 429/5xx 都回 ErrRetryableStatus，确定性 4xx 口径不动 (false,false,nil)/(true,false,nil)。
func TestCopilotRetryableSentinel(t *testing.T) {
	// 主页 429 → 可重试，home 自身仍 false。
	srv := statusServer(t, http.StatusTooManyRequests, "")
	withURL(t, &copilotHomeURL, srv.URL+"/")
	homeOK, apiOK, err := CheckCopilot(context.Background(), newTestClient())
	if homeOK || apiOK || !errors.Is(err, ErrRetryableStatus) {
		t.Fatalf("copilot 主页 429 应裹哨兵，实际 home=%v api=%v err=%v", homeOK, apiOK, err)
	}
	// 主页 200、API 502 → homeOK=true、apiOK=false 且裹哨兵。
	mux := http.NewServeMux()
	mux.HandleFunc("/home", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("/api", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusBadGateway) })
	srv2 := httptest.NewServer(mux)
	defer srv2.Close()
	withURL(t, &copilotHomeURL, srv2.URL+"/home")
	withURL(t, &copilotAPIURL, srv2.URL+"/api")
	homeOK, apiOK, err = CheckCopilot(context.Background(), newTestClient())
	if !homeOK || apiOK || !errors.Is(err, ErrRetryableStatus) {
		t.Fatalf("copilot API 502 应裹哨兵且 home=true，实际 home=%v api=%v err=%v", homeOK, apiOK, err)
	}
	// 确定性 403 主页 → (false,false,nil) 不裹哨兵不重试。
	srv3 := statusServer(t, http.StatusForbidden, "")
	withURL(t, &copilotHomeURL, srv3.URL+"/")
	homeOK, apiOK, err = CheckCopilot(context.Background(), newTestClient())
	if homeOK || apiOK || err != nil {
		t.Fatalf("copilot 主页 403 应 (false,false,nil)，实际 home=%v api=%v err=%v", homeOK, apiOK, err)
	}
}

// TestIPRiskRetryableSentinel 覆盖 r8checkplat-2：scamalytics 429/5xx
// 裹哨兵，确定性 403 仍普通 error。
func TestIPRiskRetryableSentinel(t *testing.T) {
	for _, code := range []int{http.StatusTooManyRequests, http.StatusBadGateway} {
		srv := statusServer(t, code, "")
		withURL(t, &ipRiskURL, srv.URL)
		if _, err := CheckIPRisk(context.Background(), newTestClient(), "203.0.113.9"); !errors.Is(err, ErrRetryableStatus) {
			t.Fatalf("iprisk %d 应裹哨兵，实际 err=%v", code, err)
		}
	}
	srv := statusServer(t, http.StatusForbidden, "")
	withURL(t, &ipRiskURL, srv.URL)
	if _, err := CheckIPRisk(context.Background(), newTestClient(), "203.0.113.9"); err == nil || errors.Is(err, ErrRetryableStatus) {
		t.Fatalf("iprisk 403 应普通 error 不裹哨兵，实际 err=%v", err)
	}
}

// TestGeminiRetryableSentinel 覆盖 r8checkplat-3：429/5xx 裹哨兵，
// 451 仍 ErrGeminiRegionBlocked，403 仍普通 error（非哨兵非封锁）。
func TestGeminiRetryableSentinel(t *testing.T) {
	for _, code := range []int{http.StatusTooManyRequests, http.StatusInternalServerError} {
		srv := statusServer(t, code, "")
		withURL(t, &geminiURL, srv.URL+"/")
		if _, err := CheckGemini(context.Background(), newTestClient()); !errors.Is(err, ErrRetryableStatus) {
			t.Fatalf("gemini %d 应裹哨兵，实际 err=%v", code, err)
		}
	}
	srv451 := statusServer(t, http.StatusUnavailableForLegalReasons, "")
	withURL(t, &geminiURL, srv451.URL+"/")
	if _, err := CheckGemini(context.Background(), newTestClient()); !errors.Is(err, ErrGeminiRegionBlocked) || errors.Is(err, ErrRetryableStatus) {
		t.Fatalf("gemini 451 应只裹地区封锁哨兵，实际 err=%v", err)
	}
	srv403 := statusServer(t, http.StatusForbidden, "")
	withURL(t, &geminiURL, srv403.URL+"/")
	if _, err := CheckGemini(context.Background(), newTestClient()); err == nil || errors.Is(err, ErrRetryableStatus) || errors.Is(err, ErrGeminiRegionBlocked) {
		t.Fatalf("gemini 403 应普通 error 不裹哨兵，实际 err=%v", err)
	}
}

// ---------- r8checkplat-9：client 侧结构化字段判据 ----------

// TestClientStructuredFailClosed 覆盖 r8checkplat-9：无正向证据的
// 200 一律 fail-closed（旧子串黑名单会把挑战页/裸 200 判成可用）。
func TestClientStructuredFailClosed(t *testing.T) {
	cases := []struct {
		name string
		body string
		want bool
	}{
		{"status ok 正向证据", `{"status":"ok"}`, true},
		{"status available", `{"status":"available"}`, true},
		{"裸 ok 对象无 status", `{"ok":true}`, false},
		{"空对象", `{}`, false},
		{"挑战页 HTML", "<html>Just a moment...</html>", false},
		{"含 vpn 子串但无 status", `{"note":"vpn detected"}`, false},
		{"阻断键非空压过 status", `{"status":"ok","unsupported_country":"CN"}`, false},
		{"阻断键为空不挡 status", `{"status":"ok","unsupported_countries":{}}`, true},
		{"supported=true 正向证据", `{"supported":true}`, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := statusServer(t, http.StatusOK, tc.body)
			withURL(t, &openaiClientURL, srv.URL)
			got, err := CheckClient(context.Background(), newTestClient())
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %v, want %v (body=%s)", got, tc.want, tc.body)
			}
		})
	}
}

// ---------- r8checkplat-4：父 ctx 取消贯通到平台请求 ----------

// TestNewPlatformRequestHonorsParentCtx 覆盖 r8checkplat-4：父取消后
// 子请求立即收敛，不再从 Background 跑满 30s 兜底。
func TestNewPlatformRequestHonorsParentCtx(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(blockingHandler))
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(120 * time.Millisecond)
		cancel()
	}()
	req, rcancel, err := newPlatformRequest(ctx, "GET", srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer rcancel()
	start := time.Now()
	_, err = newTestClient().Do(req)
	if err == nil {
		t.Fatal("父取消后请求应报错")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("父取消没有收敛，耗时 %v", elapsed)
	}
}

// ---------- r8checkplat-12：CF 生产池 ≥3 且全 https CF 边缘端点 ----------

// TestCFProductionPoolIsHTTPSAndAtLeastThree 断言 CfCdnApis（生产池）
// 长度 ≥3 且全为 https、且无明文 http。
// 取舍：保留 3 个已验端点 + 本断言，不扩至 6 个未验端点
// （未验端点稀释竞速命中率，见 cloudflare.go 顶部注释）。
func TestCFProductionPoolIsHTTPSAndAtLeastThree(t *testing.T) {
	if len(CfCdnApis) < 3 {
		t.Fatalf("CF 生产池应 ≥3，实际 %d: %v", len(CfCdnApis), CfCdnApis)
	}
	for _, u := range CfCdnApis {
		if !strings.HasPrefix(u, "https://") {
			t.Fatalf("CF 生产池须全 https，实际 %q", u)
		}
	}
}
