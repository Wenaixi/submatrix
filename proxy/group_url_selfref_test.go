package proxies

// 本文件锁定组间引用绝对地址的两条语义（proxy-config-09 / new-03）：
//   - 指向本程序自己的 /group/* 产物：与相对路径同口径补订阅 token，
//     否则网关 fail-closed 判 401，聚合组必然 0 节点；
//   - 指向第三方订阅源：绝不附加 token，否则等于把订阅令牌发给对方；
//   - 本机判定改用纯文本 isLoopbackLiteral，不再让 DNS 故障把公网地址判成本机。

import (
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

func TestExpandGroupRelativeURLSelfArtifactGetsToken(t *testing.T) {
	withGlobalOpts(t, config.Config{PublicURL: "https://sub-s.wenxi.dev", SubscriptionKey: "k"})

	got, err := expandGroupRelativeURL("https://sub-s.wenxi.dev/group/free-a/all.yaml")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	const want = "https://sub-s.wenxi.dev/group/free-a/all.yaml?token=k"
	if got != want {
		t.Fatalf("绝对公网自引用必须带订阅 token:\n got %q\nwant %q", got, want)
	}
}

func TestExpandGroupRelativeURLThirdPartyGetsNoToken(t *testing.T) {
	withGlobalOpts(t, config.Config{PublicURL: "https://sub-s.wenxi.dev", SubscriptionKey: "k"})

	for _, raw := range []string{
		"https://raw.githubusercontent.com/foo/bar/main/clash.yaml",
		"https://mirror.example.com/sub.yaml",
	} {
		got, err := expandGroupRelativeURL(raw)
		if err != nil {
			t.Fatalf("第三方地址不应报错: %s -> %v", raw, err)
		}
		if strings.Contains(got, "token=") {
			t.Fatalf("不得把订阅令牌发给第三方: %s", got)
		}
	}
}

func TestExpandGroupRelativeURLForeignArtifactRejected(t *testing.T) {
	withGlobalOpts(t, config.Config{PublicURL: "https://sub-s.wenxi.dev", SubscriptionKey: "k"})

	_, err := expandGroupRelativeURL("https://mirror.example.com/group/free-a/all.yaml")
	if err == nil {
		t.Fatal("产物路径但主机不同源时应明确拒绝，而不是静默 401 拿 0 节点")
	}
	if !strings.Contains(err.Error(), "/group/") || !strings.Contains(err.Error(), "public-url") {
		t.Fatalf("错误文案要说明该写什么: %v", err)
	}
}

// TestExpandGroupRelativeURLSchemeMismatchNotSameOrigin 回归 proxyconf-11：
// https 入口（默认 443）与 http://host:443 形态不得误判同源拼 token。
// 旧实现只比 effectivePort 时，http 显式 :443 的有效端口也是 "443"，
// 与 https 入口相等，会把 token 拼到 http 地址上。
func TestExpandGroupRelativeURLSchemeMismatchNotSameOrigin(t *testing.T) {
	withGlobalOpts(t, config.Config{PublicURL: "https://sub-s.wenxi.dev", SubscriptionKey: "k"})

	for _, raw := range []string{
		"http://sub-s.wenxi.dev:443/group/free-a/all.yaml",
	} {
		_, err := expandGroupRelativeURL(raw)
		if err == nil {
			t.Fatalf("scheme 不同不得判同源拼 token: %s", raw)
		}
		if !strings.Contains(err.Error(), "不同源") {
			t.Fatalf("应明确报不同源，得到: %v", err)
		}
	}
	// 同 scheme 大小写不敏感：函数级断言（大写绝对地址在 expand 入口
	// 按小写前缀分流时不进绝对分支，这里只锁 sameOriginAsSelf 本身）。
	if !sameOriginAsSelf("HTTPS://sub-s.wenxi.dev/group/free-a/all.yaml") {
		t.Fatal("同 scheme 大小写不敏感应判同源")
	}
	if sameOriginAsSelf("http://sub-s.wenxi.dev:443/group/free-a/all.yaml") {
		t.Fatal("scheme 不同不得判同源")
	}
	got, err := expandGroupRelativeURL("https://sub-s.wenxi.dev/group/free-a/all.yaml")
	if err != nil {
		t.Fatalf("同 scheme 应判同源: %v", err)
	}
	if !strings.Contains(got, "token=k") {
		t.Fatalf("同源应拼 token，得到: %q", got)
	}
	// https 显式 443 与 https 入口同源。
	got, err = expandGroupRelativeURL("https://sub-s.wenxi.dev:443/group/free-a/all.yaml")
	if err != nil {
		t.Fatalf("https 显式 443 应判同源: %v", err)
	}
	if !strings.Contains(got, "token=k") {
		t.Fatalf("同源应拼 token，得到: %q", got)
	}
}

func TestExpandGroupRelativeURLAbsoluteIgnoresDNS(t *testing.T) {
	// .invalid 永不解析。旧实现用 utils.IsLocalURL，它在 DNS 失败时保守返回 true，
	// 于是这条公网地址会被误判成本机并直接报错。
	withGlobalOpts(t, config.Config{PublicURL: "https://sub-s.wenxi.dev"})

	raw := "https://no-such-host.invalid/sub.yaml"
	got, err := expandGroupRelativeURL(raw)
	if err != nil {
		t.Fatalf("DNS 不可用不应影响「是否本机」的判定: %v", err)
	}
	if got != raw {
		t.Fatalf("公网绝对地址应原样返回: got %q", got)
	}
}
