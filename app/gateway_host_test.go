package app

// APPWEB-4：未配 public-url 时不得无条件采信 X-Forwarded-Host/Proto。
// 只有 trusted-proxy-ips 命中来源的转发头才可信，且 host 必须过字符集校验。

import (
	"testing"

	"github.com/Wenaixi/submatrix/config"
	"github.com/gin-gonic/gin"
)

func TestCanonicalBaseURLTrustsForwardedHeadersOnlyFromTrustedProxy(t *testing.T) {
	restoreGlobalConfig(t)
	config.GlobalConfig = &config.Config{PublicURL: ""}
	t.Cleanup(func() { configureTrustedProxies(nil) })

	newCtx := func(remote, xfh, xfp string) *gin.Context {
		c := shareTestContext(t, "http://internal:8199/api/shares")
		c.Request.RemoteAddr = remote
		if xfh != "" {
			c.Request.Header.Set("X-Forwarded-Host", xfh)
		}
		if xfp != "" {
			c.Request.Header.Set("X-Forwarded-Proto", xfp)
		}
		return c
	}

	cases := []struct {
		name     string
		trusted  []string
		remote   string
		xfh, xfp string
		want     string
	}{
		{"不可信来源的 XFH 被忽略", nil, "203.0.113.9:1234", "evil.example", "https", "http://internal:8199"},
		{"可信来源的 XFH/XFP 生效", []string{"127.0.0.1"}, "127.0.0.1:5000", "panel.example:8443", "https", "https://panel.example:8443"},
		{"XFH 含引号回退", []string{"127.0.0.1"}, "127.0.0.1:5000", `evil"example`, "", "http://internal:8199"},
		{"XFH 含空格回退", []string{"127.0.0.1"}, "127.0.0.1:5000", "evil example", "", "http://internal:8199"},
		{"XFH 为空时 host 回退但协议仍可信", []string{"127.0.0.1"}, "127.0.0.1:5000", "", "https", "https://internal:8199"},
		{"可信来源但非 https 协议", []string{"127.0.0.1"}, "127.0.0.1:5000", "", "http", "http://internal:8199"},
	}
	for _, tc := range cases {
		configureTrustedProxies(tc.trusted)
		if got := GetCanonicalBaseURL(newCtx(tc.remote, tc.xfh, tc.xfp)); got != tc.want {
			t.Errorf("%s: GetCanonicalBaseURL = %q, want %q", tc.name, got, tc.want)
		}
	}
}
