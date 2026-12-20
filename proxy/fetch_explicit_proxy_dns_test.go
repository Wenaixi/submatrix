package proxies

// 回归：组级显式 fetch-proxy 的初始订阅域名可能被本机 DNS 黑洞到回环地址。
// 实际连接由代理端解析，初始 URL 应放行；全局代理与重定向的 SSRF 防线不能放宽。

import (
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

func stubLoopbackRedirectLookup(t *testing.T) {
	t.Helper()
	old := redirectLookupIPAddr
	redirectLookupIPAddr = func(ctx context.Context, host string) ([]net.IPAddr, error) {
		return []net.IPAddr{
			{IP: net.ParseIP("127.0.0.1")},
			{IP: net.ParseIP("::1")},
		}, nil
	}
	t.Cleanup(func() { redirectLookupIPAddr = old })
}

func TestExplicitFetchProxyAllowsLoopbackResolvedInitialHost(t *testing.T) {
	ClearCache()
	t.Cleanup(ClearCache)
	stubLoopbackRedirectLookup(t)

	want := "proxies: []\n"
	var proxyHit atomic.Bool
	proxySrv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		proxyHit.Store(true)
		_, _ = io.WriteString(w, want)
	})
	withGlobalOpts(t, config.Config{SubUrlsTimeout: 10, SubUrlsReTry: 0})

	got, err := FetchSubsDataWithProxy("http://sinkholed.example/sub.yaml", proxySrv.URL)
	if err != nil {
		t.Fatalf("显式 fetch-proxy 下域名被本机 DNS 解析为回环时应经代理拉取成功: %v", err)
	}
	if string(got) != want {
		t.Fatalf("订阅内容不一致: got %q want %q", string(got), want)
	}
	if !proxyHit.Load() {
		t.Fatal("请求没有经过显式 fetch-proxy")
	}
}

func TestExplicitFetchProxyStillRejectsLoopbackRedirect(t *testing.T) {
	ClearCache()
	t.Cleanup(ClearCache)
	stubLoopbackRedirectLookup(t)

	var hits atomic.Int32
	proxySrv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Redirect(w, r, "http://other.example/secret", http.StatusFound)
	})
	withGlobalOpts(t, config.Config{SubUrlsTimeout: 10, SubUrlsReTry: 0})

	_, fail := fetchOnce("http://sinkholed.example/sub.yaml", true, 10, "ua", proxySrv.URL)
	if fail == nil {
		t.Fatal("显式 fetch-proxy 下重定向到回环解析域名仍必须被拒")
	}
	if !strings.Contains(fail.err.Error(), "拒绝访问本地/内网地址") {
		t.Fatalf("应返回内网地址拒绝错误，实际: %v", fail.err)
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("重定向目标不得经代理发起请求，代理命中次数=%d", got)
	}
}

func TestSystemProxyStillRejectsLoopbackResolvedInitialHost(t *testing.T) {
	ClearCache()
	t.Cleanup(ClearCache)
	stubLoopbackRedirectLookup(t)

	var proxyHit atomic.Bool
	proxySrv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		proxyHit.Store(true)
		w.WriteHeader(http.StatusOK)
	})
	withGlobalOpts(t, config.Config{SubUrlsTimeout: 10, SubUrlsReTry: 0, SystemProxy: proxySrv.URL})

	_, fail := fetchOnce("http://sinkholed.example/sub.yaml", true, 10, "ua", "")
	if fail == nil {
		t.Fatal("全局 system-proxy 的初始回环解析目标仍应被拒")
	}
	if proxyHit.Load() {
		t.Fatal("被拒目标不得经全局代理发起请求")
	}
}
