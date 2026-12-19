package proxies

// 本文件锁定第六轮拉取修复：备用 DNS 真正生效、代理模式初始 URL 内网判定、
// 以及重定向域名翻转的拒绝路径。

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// 系统 DNS 恒错、备用 DNS 返回公网 IP：应改用备用解析并直拨该 IP，
// 且两个解析入口各只调用一次（不回落域名二次解析）。
func TestGuardedDialFallbackDNSResolvesOnce(t *testing.T) {
	withGlobalOpts(t, config.Config{ListenPort: ":8199"})
	oldSys, oldFB := dialLookupIPAddr, fallbackLookup
	sysCalls, fbCalls := 0, 0
	dialLookupIPAddr = func(ctx context.Context, host string) ([]net.IPAddr, error) {
		sysCalls++
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	fallbackLookup = func(ctx context.Context, host string) []string {
		fbCalls++
		return []string{"93.184.216.34"}
	}
	t.Cleanup(func() { dialLookupIPAddr, fallbackLookup = oldSys, oldFB })

	dialed := ""
	inner := func(ctx context.Context, network, addr string) (net.Conn, error) {
		dialed = addr
		c1, c2 := net.Pipe()
		_ = c2.Close()
		return c1, nil
	}
	fn := newGuardedDialerContextWithInner("direct", inner)
	conn, err := fn(context.Background(), "tcp", "evil.example.com:8199")
	if err != nil {
		t.Fatalf("备用 DNS 解析成功后应拨号成功: %v", err)
	}
	_ = conn.Close()
	if dialed != "93.184.216.34:8199" {
		t.Fatalf("应直拨备用解析出的 IP，得到 %s", dialed)
	}
	if sysCalls != 1 || fbCalls != 1 {
		t.Fatalf("解析次数应为系统 1 次 + 备用 1 次，得到系统 %d 备用 %d", sysCalls, fbCalls)
	}
}

// 备用 DNS 返回内网 IP 时同样要被拨号前校验拒绝，不因来源不同而放宽。
func TestGuardedDialFallbackDNSInternalRejected(t *testing.T) {
	withGlobalOpts(t, config.Config{ListenPort: ":8199"})
	oldSys, oldFB := dialLookupIPAddr, fallbackLookup
	dialLookupIPAddr = func(ctx context.Context, host string) ([]net.IPAddr, error) {
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	fallbackLookup = func(ctx context.Context, host string) []string {
		return []string{"10.0.0.1"}
	}
	t.Cleanup(func() { dialLookupIPAddr, fallbackLookup = oldSys, oldFB })

	calls := 0
	inner := func(ctx context.Context, network, addr string) (net.Conn, error) {
		calls++
		return nil, nil
	}
	fn := newGuardedDialerContextWithInner("direct", inner)
	if _, err := fn(context.Background(), "tcp", "evil.example.com:8199"); err == nil {
		t.Fatal("备用 DNS 解析到内网地址应被拒")
	}
	if calls != 0 {
		t.Fatalf("被拒目标不得拨号，inner 调用 %d 次", calls)
	}
}

// 代理模式下初始 URL 即内网（10.x）：必须在发起请求前拒绝，代理零命中。
func TestProxyModeInitialInternalURLRejected(t *testing.T) {
	ClearCache()
	t.Cleanup(ClearCache)
	var proxyHit atomic.Bool
	proxySrv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		proxyHit.Store(true)
		w.WriteHeader(http.StatusOK)
	})
	withGlobalOpts(t, config.Config{SubUrlsTimeout: 10, SubUrlsReTry: 0})
	_, fail := fetchOnce("http://10.0.0.1:1/sub.yaml", true, 10, "ua", proxySrv.URL)
	if fail == nil {
		t.Fatal("代理模式下初始内网 URL 必须被拒")
	}
	if proxyHit.Load() {
		t.Fatal("被拒目标不得经代理发起任何请求")
	}
}

// 302 域名翻转不得命中内网：同一域名首跳解析为公网、次跳翻转为内网时必须拒绝，
// 且真正的内网路径零命中。代理侧会重新解析，这里是客户端能守住的最小面。
func TestProxyModeRedirectHostnameFlipToInternalRejected(t *testing.T) {
	ClearCache()
	t.Cleanup(ClearCache)

	var targetAddr string
	var secretHit atomic.Bool
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/secret" {
			secretHit.Store(true)
			_, _ = w.Write([]byte("secret"))
			return
		}
		http.Redirect(w, r, "http://flip.example:"+portOf(t, targetAddr)+"/secret", http.StatusFound)
	}))
	defer target.Close()
	targetAddr = target.Listener.Addr().String()

	// 极简正向代理：把测试域名落到真实目标，模拟「代理端重新解析」。
	proxySrv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		out, err := http.NewRequestWithContext(r.Context(), r.Method, r.URL.String(), nil)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		if out.URL.Hostname() == "flip.example" {
			out.URL.Host = targetAddr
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
	})
	defer proxySrv.Close()

	old := redirectLookupIPAddr
	calls := 0
	redirectLookupIPAddr = func(ctx context.Context, host string) ([]net.IPAddr, error) {
		calls++
		if calls == 1 {
			return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil // 首跳：公网
		}
		return []net.IPAddr{{IP: net.ParseIP("127.0.0.1")}}, nil // 翻转：内网
	}
	t.Cleanup(func() { redirectLookupIPAddr = old })

	withGlobalOpts(t, config.Config{SubUrlsTimeout: 10, SubUrlsReTry: 0})
	_, fail := fetchOnce("http://flip.example:"+portOf(t, targetAddr)+"/hop", true, 10, "ua", proxySrv.URL)
	if fail == nil {
		t.Fatal("翻转解析到内网的重定向必须被拒")
	}
	if secretHit.Load() {
		t.Fatal("被拒的内网目标不得被访问")
	}
}

// 系统与备用 DNS 都失败：返回系统解析的原始错误（不包装、不替换成备用错误），
// 且两个入口各只调用一次。
func TestGuardedDialFallbackFailureReturnsSystemError(t *testing.T) {
	withGlobalOpts(t, config.Config{ListenPort: ":8199"})
	oldSys, oldFB := dialLookupIPAddr, fallbackLookup
	sysErr := &net.DNSError{Err: "no such host", Name: "evil.example.com", IsNotFound: true}
	sysCalls, fbCalls := 0, 0
	dialLookupIPAddr = func(ctx context.Context, host string) ([]net.IPAddr, error) {
		sysCalls++
		return nil, sysErr
	}
	fallbackLookup = func(ctx context.Context, host string) []string {
		fbCalls++
		return nil
	}
	t.Cleanup(func() { dialLookupIPAddr, fallbackLookup = oldSys, oldFB })

	fn := newGuardedDialerContextWithInner("direct", func(ctx context.Context, network, addr string) (net.Conn, error) {
		t.Fatalf("解析全失败不得拨号: %s", addr)
		return nil, nil
	})
	if _, err := fn(context.Background(), "tcp", "evil.example.com:8199"); err != sysErr {
		t.Fatalf("应原样返回系统解析错误，得到 %v", err)
	}
	if sysCalls != 1 || fbCalls != 1 {
		t.Fatalf("解析次数应为系统 1 次 + 备用 1 次，得到系统 %d 备用 %d", sysCalls, fbCalls)
	}
}

// portOf 取 host:port 的端口部分。
func portOf(t *testing.T, hostPort string) string {
	t.Helper()
	_, port, err := net.SplitHostPort(hostPort)
	if err != nil {
		t.Fatalf("拆分地址失败 %s: %v", hostPort, err)
	}
	return port
}
