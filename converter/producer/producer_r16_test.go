package producer

import (
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/converter/model"
)

func r16LoonPayload(line string) []string {
	_, rest, ok := strings.Cut(line, " = ")
	if !ok {
		return nil
	}
	return r15LoonFields(rest)
}

func r16AnyTLSRaw(extra map[string]any) map[string]any {
	raw := map[string]any{
		"name": "n", "type": "anytls", "server": "1.2.3.4", "port": 443,
		"password": "pw",
	}
	for k, v := range extra {
		raw[k] = v
	}
	return raw
}

// TestLoonAnytlsBaseLineAndImplicitTLS 锁定官方 loon.js 的 anytls 基础行：
// 类型小写 anytls、位置参数为 server/port/password；TLS 隐含，任何 tls 字段
// 取值都不写 over-tls，SNI 键是 tls-name。
// 先能红：旧实现白名单与 switch 都没有 anytls，loonLine 返回 ok=false。
func TestLoonAnytlsBaseLineAndImplicitTLS(t *testing.T) {
	for _, tlsValue := range []any{nil, false, true} {
		extra := map[string]any{"sni": "a.example.com"}
		if tlsValue != nil {
			extra["tls"] = tlsValue
		}
		line := r15LoonLine(t, r16AnyTLSRaw(extra))
		parts := r16LoonPayload(line)
		if len(parts) < 4 || parts[0] != "anytls" || parts[1] != "1.2.3.4" ||
			parts[2] != "443" || parts[3] != "pw" {
			t.Fatalf("anytls 位置参数不符合官方：%q", line)
		}
		if r15CountExactField(parts, "tls-name=a.example.com") != 1 {
			t.Errorf("anytls tls=%v 应输出一次 tls-name，实际字段 %v", tlsValue, parts)
		}
		if r15HasFieldPrefix(parts, "over-tls=") || r15HasFieldPrefix(parts, "transport=") {
			t.Errorf("anytls 隐含 TLS 且仅 tcp，不应写 over-tls/transport：%q", line)
		}
		if r15HasFieldPrefix(parts, "sni=") {
			t.Errorf("anytls 的 SNI 键是 tls-name 不是 sni：%q", line)
		}
	}
}

// TestLoonAnytlsOptionalFields 锁定官方 anytls 纯 TLS 分支的可选字段与键名。
// 先能红：旧实现无 anytls 分支，loonLine 返回 ok=false。
func TestLoonAnytlsOptionalFields(t *testing.T) {
	line := r15LoonLine(t, r16AnyTLSRaw(map[string]any{
		"sni":                  "a.example.com",
		"idle-session-timeout": 30,
		"max-stream-count":     4,
		"skip-cert-verify":     true,
		"client-fingerprint":   "chrome",
		"alpn":                 []any{" h2 ", "", "http/1.1"},
		"tls-fingerprint":      "aa:bb",
		"tls-pubkey-sha256":    "cc:dd",
		"tfo":                  true,
		"udp":                  true,
		"block-quic":           "on",
		"ip-version":           "ipv4-prefer",
	}))
	for _, want := range []string{
		"anytls,1.2.3.4,443,pw",
		"idle-session-timeout=30",
		"max-stream-count=4",
		"skip-cert-verify=true",
		"tls-profile=chrome",
		`alpn="h2,http/1.1"`,
		"tls-name=a.example.com",
		"tls-cert-sha256=aa:bb",
		"tls-pubkey-sha256=cc:dd",
		"fast-open=true",
		"udp=true",
		"block-quic=true",
		"ip-mode=prefer-v4",
	} {
		if !strings.Contains(line, want) {
			t.Errorf("anytls 缺 %q：%s", want, line)
		}
	}
	if strings.Contains(line, "over-tls=") || strings.Contains(line, "uuid=") {
		t.Errorf("anytls 不应写 over-tls 或 uuid：%s", line)
	}

	off := r15LoonLine(t, r16AnyTLSRaw(map[string]any{"block-quic": "off"}))
	if !strings.Contains(off, "block-quic=false") {
		t.Errorf("block-quic=off 应输出 block-quic=false：%s", off)
	}
	// 官方只认字符串 on/off，bool true 不输出。
	boolTrue := r15LoonLine(t, r16AnyTLSRaw(map[string]any{"block-quic": true}))
	if strings.Contains(boolTrue, "block-quic") {
		t.Errorf("block-quic 为布尔值不应输出：%s", boolTrue)
	}
}

// TestLoonAnytlsIntegerSessionFields 锁定 Number.isInteger 语义：
// 只有整数值才写会话参数；字符串数字、小数、时间单位串不写，旧会话键永不输出。
func TestLoonAnytlsIntegerSessionFields(t *testing.T) {
	line := r15LoonLine(t, r16AnyTLSRaw(map[string]any{
		"idle-session-timeout":        30.5,
		"max-stream-count":            "8",
		"idle-session-check-interval": 5,
		"min-idle-session":            2,
	}))
	for _, bad := range []string{
		"idle-session-timeout", "max-stream-count",
		"idle-session-check-interval", "min-idle-session",
	} {
		if strings.Contains(line, bad+"=") {
			t.Errorf("非整数/已废弃会话参数不应输出 %s：%s", bad, line)
		}
	}

	wholeFloat := r15LoonLine(t, r16AnyTLSRaw(map[string]any{
		"idle-session-timeout": float64(12),
		"max-stream-count":     uint64(3),
	}))
	for _, want := range []string{"idle-session-timeout=12", "max-stream-count=3"} {
		if !strings.Contains(wholeFloat, want) {
			t.Errorf("整数值应输出 %q：%s", want, wholeFloat)
		}
	}
}

// TestLoonAnytlsIPVersionMapping 锁定官方 ip-version → ip-mode 映射与未知值原样。
func TestLoonAnytlsIPVersionMapping(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"dual", "ip-mode=dual"},
		{"ipv4", "ip-mode=v4-only"},
		{"ipv6", "ip-mode=v6-only"},
		{"ipv4-prefer", "ip-mode=prefer-v4"},
		{"ipv6-prefer", "ip-mode=prefer-v6"},
		{"custom", "ip-mode=custom"},
	}
	for _, tc := range cases {
		line := r15LoonLine(t, r16AnyTLSRaw(map[string]any{"ip-version": tc.in}))
		if !strings.Contains(line, tc.want) {
			t.Errorf("ip-version=%q 应输出 %q：%s", tc.in, tc.want, line)
		}
	}
}

// TestLoonAnytlsRejectsNonTCPTransport 锁定 anytls 只支持 tcp/空 network：
// 通用 lineSkipReason 会放行 ws，必须在 Loon 入口按协议拒绝，不能写成裸 anytls。
// 先能红：旧实现连 tcp 都不输出，accept 子用例失败。
func TestLoonAnytlsRejectsNonTCPTransport(t *testing.T) {
	for _, network := range []string{"", "tcp", " TCP "} {
		m := model.Normalize(r16AnyTLSRaw(map[string]any{"network": network}))
		line, ok := loonLine(m)
		if !ok || !strings.HasPrefix(line, "n = anytls,") {
			t.Errorf("anytls network=%q 应输出 anytls 行，实际 ok=%v line=%q", network, ok, line)
		}
	}
	for _, network := range []string{"ws", "WS", "grpc", "http", "h2", "xhttp"} {
		m := model.Normalize(r16AnyTLSRaw(map[string]any{"network": network}))
		out, err := produceLoon([]model.Proxy{m}, Options{IncludeUnsupportedProxy: true})
		if err != nil {
			t.Fatalf("输出失败: %v", err)
		}
		if strings.TrimSpace(string(out)) != "" {
			t.Errorf("anytls network=%q 应整条跳过，实际输出 %q", network, out)
		}
	}
}

// TestLoonAnytlsValuesSanitized 锁定 anytls 密码走行值转义，逗号不会伪造参数。
func TestLoonAnytlsValuesSanitized(t *testing.T) {
	line := r15LoonLine(t, r16AnyTLSRaw(map[string]any{"password": "p,w", "name": "n"}))
	parts := r16LoonPayload(line)
	if len(parts) < 4 || parts[3] != "p%2Cw" {
		t.Errorf("anytls 密码应转义逗号，实际 %q", line)
	}
	if r15HasFieldPrefix(parts, "w") {
		t.Errorf("密码里的逗号不得拆出伪造参数：%q", line)
	}
}
