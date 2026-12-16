package proxies

// 本文件锁定订阅拉取 Transport 的证书校验默认值（proxy-config-02）。
//
// InsecureSkipVerify 原先无条件为 true：公共 WiFi、企业透明代理、
// 被劫持的 system-proxy / fetch-proxy 都能读取订阅里的 uuid/password/psk
// 与 ?token= 订阅令牌。现在默认校验，只有 allow-insecure-sub-url 才跳过。

import (
	"net/http"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

func transportOf(t *testing.T, c *http.Client) *http.Transport {
	t.Helper()
	tr, ok := c.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("Transport 类型不符: %T", c.Transport)
	}
	return tr
}

func TestSubscriptionTransportVerifiesTLSByDefault(t *testing.T) {
	withGlobalOpts(t, config.Config{})
	ClearCache()
	t.Cleanup(ClearCache)

	tr := transportOf(t, getClient("direct"))
	if tr.TLSClientConfig == nil {
		t.Fatal("TLSClientConfig 不应为 nil")
	}
	if tr.TLSClientConfig.InsecureSkipVerify {
		t.Fatal("默认必须校验证书：关闭校验会让订阅凭据与订阅令牌可被中间人读取")
	}
}

func TestSubscriptionTransportInsecureOnlyWhenConfigured(t *testing.T) {
	withGlobalOpts(t, config.Config{AllowInsecureSubURL: true})
	ClearCache()
	t.Cleanup(ClearCache)

	if !transportOf(t, getClient("direct")).TLSClientConfig.InsecureSkipVerify {
		t.Fatal("allow-insecure-sub-url: true 时应跳过证书校验")
	}
}

// TestSchemelessFetchProxyRegistered 回归 PROXY-12：裸 host:port 按 http 代理登记与放行。
func TestSchemelessFetchProxyRegistered(t *testing.T) {
	withGlobalOpts(t, config.Config{})

	allowed := dialGuardAllowlist("127.0.0.1:10801")
	if !allowed["127.0.0.1:10801"] {
		t.Errorf("裸 127.0.0.1:10801 应登记进白名单，实际 %v", allowed)
	}
	// 带 scheme 写法行为不变。
	allowedHTTP := dialGuardAllowlist("http://127.0.0.1:10801")
	if !allowedHTTP["127.0.0.1:10801"] {
		t.Errorf("带 scheme 的代理应照常登记，实际 %v", allowedHTTP)
	}
	// 空端口仍被拒：host: 形态登记不到端点，归一后 Host 为空端口缺失。
	if got := dialGuardAllowlist("127.0.0.1:"); got["127.0.0.1:80"] {
		t.Error("host: 空端口不得登记默认端口端点")
	}
	if got := normalizeProxyAddr("host:"); got != "host:" {
		t.Errorf("host: 空端口形态不应补 scheme，归一结果不符: %q", got)
	}
	// fetchOnce 校验放行裸地址：走不到「缺少协议或主机名」的 permanent 拒绝。
	// 以真实 httptest 拉取验证代理键不再被判死（代理不可达时是连接失败而非校验失败）。
	s := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("proxies: []\n"))
	})
	_, fail := fetchOnce(s.URL, true, 5, "ua", "127.0.0.1:10801")
	if fail != nil && strings.Contains(fail.err.Error(), "缺少协议或主机名") {
		t.Errorf("裸代理地址被校验层判死，PROXY-12 未生效: %v", fail.err)
	}
}

func TestSelfPullStillWorksWithTLSVerification(t *testing.T) {
	// 本机自拉是 http://127.0.0.1:<listen-port>（无 TLS），开启校验不得打断它。
	withGlobalOpts(t, config.Config{ListenPort: ":8199"})
	ClearCache()
	t.Cleanup(ClearCache)

	s := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("vless://abc@example.com:443#n\n"))
	})
	body, fail := fetchOnce(s.URL, false, 10, "ua", "")
	if fail != nil || len(body) == 0 {
		t.Fatalf("开启证书校验后自拉回环流程被破坏: body=%d fail=%+v", len(body), fail)
	}
}
