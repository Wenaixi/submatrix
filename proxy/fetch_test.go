package proxies

import (
	"crypto/rand"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/config"
)

// TestOverrideProxyKeyDirectNotOverridden 回归 PC-2：!useProxy 硬直连时
// fetch-proxy/system-proxy 不得覆盖，回环自拉(127.0.0.1)不应经上游代理。
func TestOverrideProxyKeyDirectNotOverridden(t *testing.T) {
	if got := overrideProxyKey(false, "http://proxy.invalid:1080"); got != "direct" {
		t.Errorf("!useProxy + fetch-proxy 应直连，实际 %q", got)
	}
	if got := overrideProxyKey(true, "http://proxy.invalid:1080"); got != "http://proxy.invalid:1080" {
		t.Errorf("useProxy + fetch-proxy 应走该代理，实际 %q", got)
	}
	old := config.GlobalConfig
	config.GlobalConfig = &config.Config{SystemProxy: "http://sysproxy.invalid:7890"}
	t.Cleanup(func() { config.GlobalConfig = old })
	if got := overrideProxyKey(false, ""); got != "direct" {
		t.Errorf("!useProxy + system-proxy 应直连，实际 %q", got)
	}
}

func TestStatusErrorKeepsNumericString(t *testing.T) {
	// statusError.Error() 必须保持纯数字：fetch 层 classifyStatus 依赖该形态识别状态码。
	if got := (&statusError{code: 404}).Error(); got != "404" {
		t.Fatalf("statusError.Error() = %q, want %q", got, "404")
	}
}

func TestClassifyStatus(t *testing.T) {
	cases := []struct {
		code      int
		class     failClass
		wantFatal bool
	}{
		{404, failPermanent, true},
		{410, failPermanent, true},
		{400, failPermanent, false},
		{405, failPermanent, false},
		{401, failTransient, false}, // 换 UA / 换策略可能放行
		{403, failTransient, false},
		{429, failTransient, false},
		{500, failTransient, false},
		{503, failTransient, false},
	}
	for _, c := range cases {
		f := classifyStatus(c.code)
		if f.class != c.class || f.fatal != c.wantFatal {
			t.Errorf("classifyStatus(%d) = {class:%d fatal:%v}, want {class:%d fatal:%v}",
				c.code, f.class, f.fatal, c.class, c.wantFatal)
		}
	}
}

func newTestServer(t *testing.T, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(h)
	// httptest 用随机端口，而拉取白名单在生产环境只放行本程序监听端口
	// （2026-11-26 收窄，防止订阅源被 302 到本机任意端口）。
	// 测试显式登记自己的端点，避免为了保护测试而放宽防护。
	if u, err := url.Parse(s.URL); err == nil {
		unreg := RegisterLocalEndpointForTest(u.Host)
		t.Cleanup(unreg)
	}
	t.Cleanup(s.Close)
	return s
}

func TestFetchOnceNotFoundIsFatal(t *testing.T) {
	ClearCache()
	s := newTestServer(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(404) })
	_, fail := fetchOnce(s.URL, false, 10, "test-ua", "")
	if fail == nil || !fail.fatal || fail.class != failPermanent {
		t.Fatalf("404 应为 fatal+permanent, got %+v", fail)
	}
}

func TestFetchOnceRejectsBinary(t *testing.T) {
	ClearCache()
	bin := make([]byte, 8<<20)
	_, _ = rand.Read(bin)
	bin[3] = 0
	s := newTestServer(t, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(bin) })
	_, fail := fetchOnce(s.URL, false, 10, "test-ua", "")
	if fail == nil || !errors.Is(fail.err, errNotText) || fail.class != failPermanent {
		t.Fatalf("二进制内容应被拒绝, got %+v", fail)
	}
}

func TestFetchOnceReadsTextBody(t *testing.T) {
	ClearCache()
	want := strings.Repeat("vless://abc@example.com:443#n\n", 5000) // > sniffBytes，覆盖嗅探 + 余量读取
	s := newTestServer(t, func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, want) })
	got, fail := fetchOnce(s.URL, false, 10, "test-ua", "")
	if fail != nil {
		t.Fatalf("unexpected failure: %+v", fail)
	}
	if string(got) != want {
		t.Fatalf("body 不一致: got %d bytes, want %d bytes", len(got), len(want))
	}
}

func TestFetchOnceShortBody(t *testing.T) {
	ClearCache()
	// 小于 sniffBytes 的响应体：非空必须原样返回；空响应体按设计判为「空订阅」永久失败
	for _, body := range []string{"a", "short subscription"} {
		s := newTestServer(t, func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, body) })
		got, fail := fetchOnce(s.URL, false, 10, "test-ua", "")
		if fail != nil || string(got) != body {
			t.Fatalf("body=%q: got=%q fail=%+v", body, got, fail)
		}
	}

	// 空响应体：应判为 failPermanent（空订阅错误），而非成功
	emptySrv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {})
	_, fail := fetchOnce(emptySrv.URL, false, 10, "test-ua", "")
	if fail == nil || fail.class != failPermanent {
		t.Fatalf("空 body 应为 failPermanent, got %+v", fail)
	}
}

func TestFetchOnceRefusedTripsBreaker(t *testing.T) {
	ClearCache()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close() // 关闭监听，后续连接必然被拒绝
	// 登记该端点：白名单只放行本程序监听端口，这个随机端口需要显式豁免，
	// 否则会被 SSRF 防护拦下，测不到「拒绝连接」的真实分类。
	unreg := RegisterLocalEndpointForTest(addr)
	t.Cleanup(unreg)

	_, f1 := fetchOnce("http://"+addr+"/a", false, 10, "ua", "")
	if f1 == nil || f1.class != failPermanent || !f1.hostLevel {
		t.Fatalf("拒绝连接应为 permanent+hostLevel, got %+v", f1)
	}
	// 第二次失败后（阈值 2）熔断，同主机其它路径应瞬间返回
	_, _ = fetchOnce("http://"+addr+"/b", false, 10, "ua", "")
	start := time.Now()
	_, f3 := fetchOnce("http://"+addr+"/c", false, 10, "ua", "")
	if f3 == nil || time.Since(start) > 50*time.Millisecond {
		t.Fatalf("熔断后应瞬间失败, got %+v after %v", f3, time.Since(start))
	}
}

func TestHostBreaker(t *testing.T) {
	var b hostBreaker
	e := errors.New("boom")

	b.fail("k", e, false)
	if b.check("k") != nil {
		t.Fatal("首次失败不应熔断")
	}
	b.fail("k", e, false)
	if b.check("k") == nil {
		t.Fatal("第二次失败应熔断")
	}
	b.ok("k")
	if b.check("k") != nil {
		t.Fatal("成功后应清除熔断")
	}

	b.fail("dns", e, true) // definitive：1 次即熔断
	if b.check("dns") == nil {
		t.Fatal("确定性失败应立即熔断")
	}
	b.clear()
	if b.check("dns") != nil {
		t.Fatal("clear 后应无熔断")
	}
}

func TestClassifyTransportError(t *testing.T) {
	notFound := &net.DNSError{Err: "no such host", Name: "x.invalid", IsNotFound: true}
	if f := classifyTransportError(notFound); f.class != failPermanent || !f.hostLevel || !f.definitive {
		t.Errorf("DNS 不存在应为 permanent+hostLevel+definitive, got %+v", f)
	}
	refused := &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connect: connection refused")}
	if f := classifyTransportError(refused); f.class != failPermanent || !f.hostLevel {
		t.Errorf("拒绝连接应为 permanent+hostLevel, got %+v", f)
	} else if f.proxyLevel {
		t.Errorf("目标主机拒绝连接不应记在上游代理上, got %+v", f)
	}
	// 连接上游代理本身被拒：必须标 proxyLevel，否则熔断只按「代理+目标主机」各记一份，
	// 代理整体不可用时代理级熔断（proxyKey|<proxy>）永远不触发（P3-F4）。
	refusedViaProxy := &net.OpError{Op: "proxyconnect", Net: "tcp", Err: errors.New("connect: connection refused")}
	if f := classifyTransportError(refusedViaProxy); !f.proxyLevel || !f.hostLevel {
		t.Errorf("连接上游代理被拒应记在代理上, got %+v", f)
	}
	if f := classifyTransportError(io.ErrUnexpectedEOF); f.class != failTransient {
		t.Errorf("EOF 应视为瞬时错误, got %+v", f)
	}
}

func TestClientCacheKeyIncludesFingerprint(t *testing.T) {
	withGlobalOpts(t, config.Config{AllowInsecureSubURL: false, ListenPort: ":8199"})
	a := clientCacheKey("direct")
	withGlobalOpts(t, config.Config{AllowInsecureSubURL: true, ListenPort: ":8199"})
	b := clientCacheKey("direct")
	if a == b {
		t.Fatal("TLS 开关变化必须改变缓存键")
	}
	withGlobalOpts(t, config.Config{AllowInsecureSubURL: false, ListenPort: ":9000"})
	c := clientCacheKey("direct")
	if a == c {
		t.Fatal("监听端口变化必须改变缓存键")
	}
}

// TestFetchSubsDataWithProxyUsesProxy 验证组级 fetch-proxy 真正生效：
// 目标地址 198.51.100.1:1（TEST-NET-2 文档网段，无监听）直连必然失败，
// 且不是回环字面量、不会被 isLoopbackLiteral 的策略拦截，
// 只有经由前置代理才能拿到数据；因此返回正确内容即证明请求确实走了代理。
func TestFetchSubsDataWithProxyUsesProxy(t *testing.T) {
	ClearCache()
	proxyHit := make(chan string, 1)
	want := strings.Repeat("vless://abc@example.com:443#n\n", 100)

	// 前置代理：收到任何请求都直接返回订阅内容，并记录被访问的 URI
	proxySrv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case proxyHit <- r.RequestURI:
		default:
		}
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, want)
	})

	// 目标：198.51.100.1:1 无监听，直连必失败（非回环，避免被策略链在代理前拒掉）
	deadURL := "http://198.51.100.1:1/sub.yaml"

	withGlobalOpts(t, config.Config{SubUrlsTimeout: 10, SubUrlsReTry: 0})

	got, err := FetchSubsDataWithProxy(deadURL, proxySrv.URL)
	if err != nil {
		t.Fatalf("经代理拉取应成功, got %v", err)
	}
	if string(got) != want {
		t.Fatalf("内容不一致: got %d bytes, want %d bytes", len(got), len(want))
	}

	select {
	case uri := <-proxyHit:
		// HTTP 代理收到的 RequestURI 是绝对形式的目标地址
		if !strings.Contains(uri, deadURL) {
			t.Fatalf("代理收到的请求不是目标订阅地址: %s", uri)
		}
	default:
		t.Fatal("代理未被访问，说明请求没有走 fetch-proxy")
	}
}

// TestFetchSubsDataWithProxyEmptyFallsBack 验证未配置 fetch-proxy 时不改变旧行为。
func TestFetchSubsDataWithProxyEmptyFallsBack(t *testing.T) {
	ClearCache()
	want := "proxies: []\n"
	// 目标站点直接可达：空代理参数应走直连策略链并成功
	s := newTestServer(t, func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, want) })
	withGlobalOpts(t, config.Config{SubUrlsTimeout: 10, SubUrlsReTry: 0})

	got, err := FetchSubsDataWithProxy(s.URL, "")
	if err != nil {
		t.Fatalf("空代理应等价于直连拉取, got %v", err)
	}
	if string(got) != want {
		t.Fatalf("内容不一致: got %q", string(got))
	}
}

// TestFetchSubsDataZeroRetryAttemptsOnce 回归 P3-F5：
// maxRetries := max(1, sub-urls-retry) 让配置 0 仍重试一轮并 sleep，
// 同时使「maxRetries == 0」的错误包装分支永远不可达。0 次重试就该只请求一次。
func TestFetchSubsDataZeroRetryAttemptsOnce(t *testing.T) {
	ClearCache()
	var hits atomic.Int32
	s := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	})
	withGlobalOpts(t, config.Config{SubUrlsTimeout: 10, SubUrlsReTry: 0, SubUrlsRetryInterval: 1})

	_, err := FetchSubsDataWithProxy(s.URL, "")
	if err == nil {
		t.Fatal("5xx 应返回失败")
	}
	if n := hits.Load(); n != 1 {
		t.Errorf("sub-urls-retry=0 应只请求 1 次，实际 %d 次", n)
	}
}
