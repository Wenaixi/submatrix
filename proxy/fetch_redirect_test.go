package proxies

// 本文件锁定跨主机重定向的头处理（PROXY-1）与 3xx 超限处理（PROXY-11）。

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
)

func mustReq(t *testing.T, raw string) *http.Request {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, raw, nil)
	if err != nil {
		t.Fatal(err)
	}
	return req
}

// TestCrossHostRedirectStripsHeaders 回归 PROXY-1：跨主机跳转必须剥 Referer 与 Authorization。
func TestCrossHostRedirectStripsHeaders(t *testing.T) {
	ClearCache()
	t.Cleanup(ClearCache)

	client := getClient("direct")
	if client.CheckRedirect == nil {
		t.Fatal("CheckRedirect 未设置")
	}
	via := []*http.Request{mustReq(t, "http://127.0.0.1:8199/group/a/all.yaml?token=secret")}

	// 跨主机：Referer/Authorization/X-API-Key 全部剥除。
	req := mustReq(t, "https://third.example/sub?token=secret")
	req.Header.Set("Referer", "http://127.0.0.1:8199/group/a/all.yaml?token=secret")
	req.Header.Set("Authorization", "Bearer gh-token")
	req.Header.Set("X-API-Key", "secret-key")
	if err := client.CheckRedirect(req, via); err != nil {
		t.Fatalf("跨主机重定向不应报错: %v", err)
	}
	if got := req.Header.Get("Referer"); got != "" {
		t.Errorf("跨主机 Referer 未剥除: %q", got)
	}
	if got := req.Header.Get("Authorization"); got != "" {
		t.Errorf("跨主机 Authorization 未剥除: %q", got)
	}
	if got := req.Header.Get("X-API-Key"); got != "" {
		t.Errorf("跨主机 X-API-Key 未剥除: %q", got)
	}

	// 同主机：头保留不变。
	same := mustReq(t, "http://127.0.0.1:8199/group/a/other.yaml")
	same.Header.Set("Referer", "http://127.0.0.1:8199/group/a/all.yaml?token=secret")
	same.Header.Set("Authorization", "Bearer gh-token")
	if err := client.CheckRedirect(same, via); err != nil {
		t.Fatalf("同主机重定向不应报错: %v", err)
	}
	if got := same.Header.Get("Referer"); got == "" {
		t.Error("同主机 Referer 不应被删")
	}
	if got := same.Header.Get("Authorization"); got == "" {
		t.Error("同主机 Authorization 不应被删")
	}
}

// TestHTTPSDowngradeRedirectRejected 回归 PROXY-1：https→http 降级直接拒绝。
func TestHTTPSDowngradeRedirectRejected(t *testing.T) {
	ClearCache()
	t.Cleanup(ClearCache)

	client := getClient("direct")
	via := []*http.Request{mustReq(t, "https://example.com/sub?token=secret")}
	req := mustReq(t, "http://example.com/sub")
	err := client.CheckRedirect(req, via)
	if err == nil {
		t.Fatal("https→http 降级跳转必须被拒")
	}
	if strings.Contains(err.Error(), "secret") {
		t.Errorf("错误文案不得带明文 token: %v", err)
	}
}

// TestFetchOnceRedirectLimitNotParsedAsSubscription 回归 PROXY-11：
// 连续 3xx 超限后，ErrMsg 应含状态码，不把提示页当订阅报「未知格式」。
func TestFetchOnceRedirectLimitNotParsedAsSubscription(t *testing.T) {
	ClearCache()
	t.Cleanup(ClearCache)

	s := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		u, _ := url.Parse(r.URL.String())
		_ = u
		http.Redirect(w, r, "/loop", http.StatusFound)
	})
	_, fail := fetchOnce(s.URL+"/start?token=secret", false, 10, "ua", "")
	if fail == nil {
		t.Fatal("重定向超限应返回失败，而不是把 3xx 正文当订阅")
	}
	if !strings.Contains(fail.err.Error(), "重定向") || !strings.Contains(fail.err.Error(), "302") {
		t.Errorf("ErrMsg 应留重定向状态码，实际: %v", fail.err)
	}
	if strings.Contains(fail.err.Error(), "未知格式") {
		t.Errorf("3xx 正文不应进解析器报未知格式: %v", fail.err)
	}
	if fail.class != failTransient {
		t.Errorf("3xx 超限应为 transient，实际 class=%v", fail.class)
	}
}

// 代理模式下 302 到回环地址必须被拒，且内网目标不得被访问：
// 配了代理时 DialContext 只拨代理，guardDialer 看不到真实目标，CheckRedirect 是唯一校验点。
func TestProxyModeRedirectToLoopbackRejected(t *testing.T) {
	ClearCache()
	t.Cleanup(ClearCache)

	var targetHit atomic.Bool
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHit.Store(true)
		_, _ = w.Write([]byte("hit"))
	}))
	defer target.Close()

	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/secret", http.StatusFound)
	}))
	defer source.Close()

	// 极简正向代理：HTTP 代理请求的 URL 是绝对形式，直接转发即可。
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		out, err := http.NewRequestWithContext(r.Context(), r.Method, r.URL.String(), nil)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		resp, err := http.DefaultTransport.RoundTrip(out)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		for k, vs := range resp.Header {
			for _, v := range vs {
				w.Header().Add(k, v)
			}
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}))
	defer proxySrv.Close()

	_, fail := fetchOnce(source.URL+"/start", true, 10, "ua", proxySrv.URL)
	if fail == nil {
		t.Fatal("代理模式下 302 到 127.0.0.1 必须被拒")
	}
	if targetHit.Load() {
		t.Fatal("被拒的内网目标不得被访问")
	}
}

// 公网目标的重定向放行（解析替身，避免真实 DNS 与网络）。
func TestProxyModeRedirectToPublicAllowed(t *testing.T) {
	ClearCache()
	t.Cleanup(ClearCache)
	old := redirectLookupIPAddr
	redirectLookupIPAddr = func(ctx context.Context, host string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
	}
	defer func() { redirectLookupIPAddr = old }()

	client := getClient("http://127.0.0.1:1")
	via := []*http.Request{mustReq(t, "https://origin.example/sub")}
	req := mustReq(t, "https://cdn.example/node.yaml")
	if err := client.CheckRedirect(req, via); err != nil {
		t.Fatalf("公网目标应放行，得到 %v", err)
	}
}
