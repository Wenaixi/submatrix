package producer

import (
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/converter/model"
)

func r17Base(typ string, extra map[string]any) map[string]any {
	raw := map[string]any{
		"name": "n", "type": typ, "server": "1.2.3.4", "port": 443,
	}
	switch typ {
	case "ss":
		raw["cipher"] = "aes-128-gcm"
		raw["password"] = "pw"
	case "ssr":
		raw["cipher"] = "aes-128-gcm"
		raw["password"] = "pw"
		raw["protocol"] = "origin"
		raw["obfs"] = "plain"
	case "trojan", "hysteria2", "anytls":
		raw["password"] = "pw"
	case "vmess", "vless":
		raw["uuid"] = "11111111-2222-3333-4444-555555555555"
	case "http", "socks5":
		raw["username"] = "u"
		raw["password"] = "pw"
	}
	for k, v := range extra {
		raw[k] = v
	}
	return raw
}

func r17Line(t *testing.T, typ string, extra map[string]any) (string, []string) {
	t.Helper()
	line := r15LoonLine(t, r17Base(typ, extra))
	return line, r16LoonPayload(line)
}

func r17HasPrefix(fields []string, prefix string) bool {
	for _, f := range fields {
		if strings.HasPrefix(f, prefix) {
			return true
		}
	}
	return false
}

// TestLoonHTTPAndOptionalTLSFields 锁定官方 loon.js：
// http 的 sni / skip-cert-verify 不依赖 tls；tls-profile / alpn 仅 tls 时写。
// 先能红：旧实现 http 非 tls 不写 sni/scv，且 http 从不写 profile/alpn。
func TestLoonHTTPAndOptionalTLSFields(t *testing.T) {
	line, fields := r17Line(t, "http", map[string]any{
		"sni": "a.example.com", "skip-cert-verify": true,
		"client-fingerprint": "chrome", "alpn": []any{"h2", "http/1.1"},
	})
	for _, want := range []string{"sni=a.example.com", "skip-cert-verify=true"} {
		if r15CountExactField(fields, want) != 1 {
			t.Errorf("http 非 tls 应输出 %q 一次，实际字段 %v（%s）", want, fields, line)
		}
	}
	if r17HasPrefix(fields, "over-tls") {
		t.Errorf("http 不应输出 over-tls：%s", line)
	}
	if strings.Contains(line, "tls-profile") || strings.Contains(line, "alpn=") {
		t.Errorf("http 非 tls 不应输出 tls-profile/alpn：%s", line)
	}

	line, fields = r17Line(t, "http", map[string]any{
		"tls": true, "client-fingerprint": "chrome", "alpn": []any{"h2", "http/1.1"},
	})
	if r15CountExactField(fields, "HTTPS") != 1 {
		t.Errorf("http tls=true 类型应为 HTTPS：%s", line)
	}
	for _, want := range []string{"tls-profile=chrome", `alpn="h2,http/1.1"`} {
		if !strings.Contains(line, want) {
			t.Errorf("http tls=true 缺 %q：%s", want, line)
		}
	}
}

// TestLoonTLSMetadataPerProtocol 锁定 tls-profile/alpn 的协议条件：
// trojan/hysteria2/anytls 隐含 TLS 无条件；vmess 仅 tls；vless 仅 tls 或 flow。
// 先能红：旧实现仅 socks5/anytls 写，http/trojan/vmess/vless/hysteria2 缺。
func TestLoonTLSMetadataPerProtocol(t *testing.T) {
	meta := map[string]any{
		"client-fingerprint": "chrome", "alpn": []any{"h2", "http/1.1"},
	}
	cases := []struct {
		name    string
		typ     string
		extra   map[string]any
		wantYes bool
	}{
		{"trojan 隐含 TLS 无条件", "trojan", meta, true},
		{"hysteria2 隐含 TLS 无条件", "hysteria2", meta, true},
		{"vmess 非 tls 不写", "vmess", meta, false},
		{"vmess tls 写", "vmess", map[string]any{"client-fingerprint": "chrome", "alpn": []any{"h2", "http/1.1"}, "tls": true}, true},
		{"vless 非 tls 无 flow 不写", "vless", meta, false},
		{"vless 非 tls 有 flow 写", "vless", map[string]any{"client-fingerprint": "chrome", "alpn": []any{"h2", "http/1.1"}, "flow": "xtls-rprx-vision"}, true},
		{"vless tls 写", "vless", map[string]any{"client-fingerprint": "chrome", "alpn": []any{"h2"}, "tls": true}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			line, _ := r17Line(t, tc.typ, tc.extra)
			hasProfile := strings.Contains(line, "tls-profile=chrome")
			hasALPN := strings.Contains(line, "alpn=")
			if hasProfile != tc.wantYes || hasALPN != tc.wantYes {
				t.Errorf("tls-profile=%v alpn=%v，期望都=%v：%s", hasProfile, hasALPN, tc.wantYes, line)
			}
		})
	}
}

// TestLoonCertificatePinsAllTLSProtocols 锁定证书钉：tls-fingerprint 映射到
// tls-cert-sha256，tls-pubkey-sha256 同名；常见 Clash 字段 fingerprint 作为回退。
// 先能红：旧实现只有 anytls 写证书钉，且不读 fingerprint 回退。
func TestLoonCertificatePinsAllTLSProtocols(t *testing.T) {
	pins := map[string]any{
		"tls-fingerprint": "aa:bb", "tls-pubkey-sha256": "cc:dd",
	}
	for _, typ := range []string{"trojan", "vmess", "vless", "hysteria2", "anytls"} {
		t.Run(typ, func(t *testing.T) {
			line, fields := r17Line(t, typ, pins)
			for _, want := range []string{"tls-cert-sha256=aa:bb", "tls-pubkey-sha256=cc:dd"} {
				if r15CountExactField(fields, want) != 1 {
					t.Errorf("%s 应输出 %q 一次，实际字段 %v（%s）", typ, want, fields, line)
				}
			}
		})
	}

	line, fields := r17Line(t, "anytls", map[string]any{"fingerprint": "ee:ff"})
	if r15CountExactField(fields, "tls-cert-sha256=ee:ff") != 1 {
		t.Errorf("anytls 应回退 fingerprint 写 tls-cert-sha256：%s", line)
	}
	line, fields = r17Line(t, "trojan", map[string]any{"fingerprint": "ee:ff"})
	if r15CountExactField(fields, "tls-cert-sha256=ee:ff") != 1 {
		t.Errorf("trojan 应回退 fingerprint 写 tls-cert-sha256：%s", line)
	}
	line, _ = r17Line(t, "trojan", map[string]any{"client-fingerprint": "chrome"})
	if strings.Contains(line, "tls-cert-sha256") {
		t.Errorf("client-fingerprint 不是证书钉，不应写 tls-cert-sha256：%s", line)
	}
}

// TestLoonVMessAlterIDAndAEAD 锁定官方 vmess alterId/aead 语义：
// aead 存在时 true→0 / false→1 覆盖 alterId；否则用 alterId；两者均缺省写 0。
// 先能红：旧实现完全不写 alterId。
func TestLoonVMessAlterIDAndAEAD(t *testing.T) {
	cases := []struct {
		name  string
		extra map[string]any
		want  string
	}{
		{"alterId=64", map[string]any{"alterId": 64}, "alterId=64"},
		{"aead=true 覆盖为 0", map[string]any{"alterId": 64, "aead": true}, "alterId=0"},
		{"aead=false 覆盖为 1", map[string]any{"alterId": 64, "aead": false}, "alterId=1"},
		{"都缺省写 0", nil, "alterId=0"},
		{"aead 字符串 false 按 JS 真值为真", map[string]any{"alterId": 64, "aead": "false"}, "alterId=0"},
		{"aead 空串按 JS 真值为假", map[string]any{"alterId": 64, "aead": ""}, "alterId=1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			line, fields := r17Line(t, "vmess", tc.extra)
			if r15CountExactField(fields, tc.want) != 1 {
				t.Errorf("vmess 应输出 %q 一次，实际字段 %v（%s）", tc.want, fields, line)
			}
		})
	}
}

// TestLoonSSUDPOverTCP 锁定官方 shadowsocks udp-over-tcp：
// udp-over-tcp 为真、version 严格数值 2、且无 obfs 插件时才写。
// 先能红：旧实现从不写 udp-over-tcp。
func TestLoonSSUDPOverTCP(t *testing.T) {
	cases := []struct {
		name  string
		extra map[string]any
		want  bool
	}{
		{"version 2 且无插件写", map[string]any{"udp-over-tcp": true, "udp-over-tcp-version": 2}, true},
		{"字符串 true 按 JS 真值写", map[string]any{"udp-over-tcp": "true", "udp-over-tcp-version": 2}, true},
		{"缺 version 不写", map[string]any{"udp-over-tcp": true}, false},
		{"version 1 不写", map[string]any{"udp-over-tcp": true, "udp-over-tcp-version": 1}, false},
		{"version 字符串 2 不写", map[string]any{"udp-over-tcp": true, "udp-over-tcp-version": "2"}, false},
		{"obfs 插件不写", map[string]any{"udp-over-tcp": true, "udp-over-tcp-version": 2, "plugin": "obfs", "plugin-opts": map[string]any{"mode": "http"}}, false},
		{"simple-obfs 插件不写", map[string]any{"udp-over-tcp": true, "udp-over-tcp-version": 2, "plugin": "simple-obfs", "plugin-opts": map[string]any{"mode": "tls"}}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			line, fields := r17Line(t, "ss", tc.extra)
			got := r15CountExactField(fields, "udp-over-tcp=true")
			if tc.want && got != 1 {
				t.Errorf("ss 应输出 udp-over-tcp=true 一次，实际字段 %v（%s）", fields, line)
			}
			if !tc.want && got != 0 {
				t.Errorf("ss 不应输出 udp-over-tcp：%s", line)
			}
		})
	}
}

// TestLoonBlockQuicAndIPModeAllProtocols 锁定 block-quic / ip-mode 对所有
// Loon 行式协议生效，且每个字段恰好一次（防旧 anytls 内联与 helper 双写）。
// 先能红：旧实现只有 anytls 输出这两项。
func TestLoonBlockQuicAndIPModeAllProtocols(t *testing.T) {
	for _, typ := range []string{"ss", "ssr", "trojan", "vmess", "vless", "hysteria2", "http", "socks5", "anytls"} {
		t.Run(typ, func(t *testing.T) {
			line, fields := r17Line(t, typ, map[string]any{"block-quic": "on", "ip-version": "ipv6"})
			if r15CountExactField(fields, "block-quic=true") != 1 {
				t.Errorf("%s 应恰好输出一次 block-quic=true，实际字段 %v（%s）", typ, fields, line)
			}
			if r15CountExactField(fields, "ip-mode=v6-only") != 1 {
				t.Errorf("%s 应恰好输出一次 ip-mode=v6-only，实际字段 %v（%s）", typ, fields, line)
			}

			line, fields = r17Line(t, typ, map[string]any{"block-quic": "off"})
			if r15CountExactField(fields, "block-quic=false") != 1 {
				t.Errorf("%s block-quic=off 应恰好输出一次 false，实际字段 %v（%s）", typ, fields, line)
			}
			line, fields = r17Line(t, typ, map[string]any{"block-quic": true})
			if r17HasPrefix(fields, "block-quic=") {
				t.Errorf("%s block-quic 为布尔值不应输出：%s", typ, line)
			}
		})
	}
}

func TestLoonBaseStillValid(t *testing.T) {
	// 面板字段齐全但未触发新字段时，基础行仍应保持协议名与位置参数。
	for _, typ := range []string{"ss", "ssr", "trojan", "vmess", "vless", "hysteria2", "http", "socks5", "anytls"} {
		line, ok := loonLine(model.Normalize(r17Base(typ, nil)))
		if !ok {
			t.Fatalf("%s: loonLine 应支持该协议", typ)
		}
		if !strings.Contains(line, "n = ") {
			t.Errorf("%s 基础行异常：%q", typ, line)
		}
	}
}
