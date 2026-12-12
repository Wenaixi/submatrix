package proxies

// 本文件锁定订阅拉取 Transport 的证书校验默认值（proxy-config-02）。
//
// InsecureSkipVerify 原先无条件为 true：公共 WiFi、企业透明代理、
// 被劫持的 system-proxy / fetch-proxy 都能读取订阅里的 uuid/password/psk
// 与 ?token= 订阅令牌。现在默认校验，只有 allow-insecure-sub-url 才跳过。

import (
	"net/http"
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
