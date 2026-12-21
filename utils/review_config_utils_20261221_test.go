package utils

import (
	"net"
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// 单元 config-utils 的回归测试（2026-12-21 评审）。
// 每条断言在修复前都必须能红，修复后绿。

// config-utils-r1：GOMEMLIMIT 是用户对 Go 运行时的显式意图，
// 不能因为当前环境没被识别成 Docker 就被物理内存探测覆盖。
func TestReviewGOMEMLIMITHonoredOutsideDocker(t *testing.T) {
	t.Setenv("GOMEMLIMIT", "123MiB")
	if got, want := ResolveMemoryLimit(0, 0.75), int64(123)<<20; got != want {
		t.Fatalf("显式 GOMEMLIMIT 应优先于物理内存探测，got %d want %d", got, want)
	}
}

// config-utils-r2：SSR 的 protocol/obfs 及其参数决定握手方式，
// 指纹缺失会让去重把两个互斥的节点合并、静默丢掉一个。
func TestReviewProxyKeyDistinguishesSSRHandshake(t *testing.T) {
	a := map[string]any{
		"type": "ssr", "server": "1.2.3.4", "port": 8388,
		"cipher": "aes-256-cfb", "password": "pw",
		"protocol": "origin", "obfs": "plain",
	}
	b := map[string]any{
		"type": "ssr", "server": "1.2.3.4", "port": 8388,
		"cipher": "aes-256-cfb", "password": "pw",
		"protocol": "auth_aes128_md5", "obfs": "tls1.2_ticket_auth",
		"protocol-param": "1:abc", "obfs-param": "cdn.example.com",
	}
	if GenerateProxyKey(a) == GenerateProxyKey(b) {
		t.Fatal("SSR protocol/obfs 不同应指纹不同")
	}
	if got := len(DeduplicateNodes([]map[string]any{a, b})); got != 2 {
		t.Fatalf("握手参数互斥的 SSR 节点不得合并，实际保留 %d 个", got)
	}
}

// config-utils-r2：VMess alterId 0（AEAD）与 64（legacy）是不同握手方式；
// 同时 alterId 缺失与 0 等价，不能把等价的两条拆开。
func TestReviewProxyKeyDistinguishesVMessAlterID(t *testing.T) {
	aead := map[string]any{"type": "vmess", "server": "1.2.3.4", "port": 443, "uuid": "u", "cipher": "auto", "alterId": 0}
	legacy := map[string]any{"type": "vmess", "server": "1.2.3.4", "port": 443, "uuid": "u", "cipher": "auto", "alterId": 64}
	if GenerateProxyKey(aead) == GenerateProxyKey(legacy) {
		t.Fatal("VMess alterId 0 与 64 应指纹不同")
	}
	if got := len(DeduplicateNodes([]map[string]any{aead, legacy})); got != 2 {
		t.Fatalf("alterId 不同的 VMess 节点不得合并，实际保留 %d 个", got)
	}
	missing := map[string]any{"type": "vmess", "server": "1.2.3.4", "port": 443, "uuid": "u", "cipher": "auto"}
	zeroAlias := map[string]any{"type": "vmess", "server": "1.2.3.4", "port": 443, "uuid": "u", "cipher": "auto", "alter_id": 0}
	if GenerateProxyKey(missing) != GenerateProxyKey(zeroAlias) {
		t.Fatal("alterId 缺失与 0 应等价（同一 AEAD 节点）")
	}
}

// config-utils-r3：NAT64/6to4 地址会把内网 IPv4 藏在 IPv6 里，
// IsInternalIP 必须还原后再判定，否则过渡网络下 SSRF 拦截被整体绕过。
func TestReviewIsInternalIPUnwrapsTransitionNetworks(t *testing.T) {
	for _, s := range []string{
		"64:ff9b::a9fe:a9fe",   // NAT64 -> 169.254.169.254 元数据
		"64:ff9b::0a00:0001",   // NAT64 -> 10.0.0.1
		"64:ff9b:1::a9fe:a9fe", // RFC 8215 本地 NAT64 前缀
		"2002:a9fe:a9fe::1",    // 6to4 -> 169.254.169.254
	} {
		if ip := net.ParseIP(s); !IsInternalIP(ip) {
			t.Errorf("%s 嵌入内网 IPv4，应判内网", s)
		}
	}
	// 嵌入公网 IPv4 的过渡地址不得误伤。
	for _, s := range []string{"64:ff9b::0808:0808", "2002:0808:0808::1"} {
		if ip := net.ParseIP(s); IsInternalIP(ip) {
			t.Errorf("%s 嵌入公网 IPv4，不应判内网", s)
		}
	}
}

// config-utils-r4：探测侧补 scheme/尾斜杠、拼接侧却不补，会让
// 「探测成功」与「实际可用」断链；只配 ghproxy-group 时还必须用命中值。
func TestReviewWarpURLNormalizesGhProxy(t *testing.T) {
	oldCfg := config.GlobalConfig
	oldUsed := GithubProxyUsed()
	t.Cleanup(func() {
		config.GlobalConfig = oldCfg
		ghProxyUsed.Store(oldUsed)
	})
	ghProxyUsed.Store("") // 隔离：先验证 GlobalConfig 回退

	raw := "https://raw.githubusercontent.com/foo/bar/main/clash.yaml"

	config.GlobalConfig = &config.Config{GithubProxy: "https://gh.example"}
	if got, want := WarpURL(raw, true), "https://gh.example/"+raw; got != want {
		t.Fatalf("无尾斜杠代理应归一化，got %q want %q", got, want)
	}

	config.GlobalConfig = &config.Config{GithubProxy: "gh.example"}
	if got, want := WarpURL(raw, true), "https://gh.example/"+raw; got != want {
		t.Fatalf("无 scheme 代理应归一化，got %q want %q", got, want)
	}

	// 只配 ghproxy-group 时 GlobalConfig.GithubProxy 为空，
	// 探测命中的归一化值在 GithubProxyUsed 里，拼接必须用它。
	config.GlobalConfig = &config.Config{}
	ghProxyUsed.Store("https://group.example/")
	if got, want := WarpURL(raw, true), "https://group.example/"+raw; got != want {
		t.Fatalf("应使用探测命中的代理，got %q want %q", got, want)
	}
}
