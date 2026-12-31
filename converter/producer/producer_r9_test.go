package producer

import (
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/converter/model"
)

// TestLoonPreservesSkipCertVerifyForTLSProtocols 锁定 Loon 的 vmess/vless/hysteria2
// 三个 TLS 协议必须保留 skip-cert-verify（此前只有 trojan/http/socks5 写）。
// 先能红：把三处 if 分支删掉后，带 skip-cert-verify=true 的节点行将不含该键。
func TestLoonPreservesSkipCertVerifyForTLSProtocols(t *testing.T) {
	const uuid = "11111111-2222-3333-4444-555555555555"
	cases := []struct {
		name  string
		typ   string
		extra map[string]any
		want  bool
	}{
		{"vmess tls 且跳过校验", "vmess", map[string]any{"uuid": uuid, "tls": true, "skip-cert-verify": true}, true},
		{"vmess 无 tls 不输出", "vmess", map[string]any{"uuid": uuid, "skip-cert-verify": true}, false},
		{"vless tls 且跳过校验", "vless", map[string]any{"uuid": uuid, "tls": true, "skip-cert-verify": true}, true},
		{"vless scv=false 不输出", "vless", map[string]any{"uuid": uuid, "tls": true, "skip-cert-verify": false}, false},
		{"hysteria2 隐含 TLS 且跳过校验", "hysteria2", map[string]any{"password": "pw", "skip-cert-verify": true}, true},
		{"hysteria2 scv=false 不输出", "hysteria2", map[string]any{"password": "pw"}, false},
	}
	for _, c := range cases {
		m := map[string]any{"name": "scv-" + c.typ, "type": c.typ, "server": "1.2.3.4", "port": 443}
		for k, v := range c.extra {
			m[k] = v
		}
		line, ok := loonLine(model.Normalize(m))
		if !ok {
			t.Fatalf("%s: loonLine 应能写出该节点", c.name)
		}
		if got := strings.Contains(line, "skip-cert-verify=true"); got != c.want {
			t.Errorf("%s: skip-cert-verify=%v，期望 %v（line=%s）", c.name, got, c.want, line)
		}
	}
}

// TestVmessSecurityPreservesCipher 锁定 vmess 的 security 字段：sing-box 与 Egern
// 都从节点 cipher 取（缺省 auto；未知取值回退 auto，不得原样写进严格解码的配置）。
// 先能红：把 sing-box 改回恒写 "auto" 时 aes-128-gcm 那格失败。
func TestVmessSecurityPreservesCipher(t *testing.T) {
	const uuid = "11111111-2222-3333-4444-555555555555"
	newNode := func(cipher any) model.Proxy {
		m := map[string]any{"name": "v", "type": "vmess", "server": "1.2.3.4", "port": 443, "uuid": uuid}
		if cipher != nil {
			m["cipher"] = cipher
		}
		return model.Normalize(m)
	}
	cases := []struct {
		name   string
		cipher any
		want   string
	}{
		{"显式 aes-128-gcm 保留", "aes-128-gcm", "aes-128-gcm"},
		{"大小写归一", "Chacha20-Poly1305", "chacha20-poly1305"},
		{"缺省 auto", nil, "auto"},
		{"未知值回退 auto", "aes-256-gcm", "auto"},
	}
	for _, c := range cases {
		p := newNode(c.cipher)
		ob, ok := toSingBoxOutbound(p)
		if !ok {
			t.Fatalf("%s: sing-box 应能写出 vmess", c.name)
		}
		if ob["security"] != c.want {
			t.Errorf("%s: sing-box security=%v，期望 %v", c.name, ob["security"], c.want)
		}
		egernDoc, err := produceEgern([]model.Proxy{p}, Options{})
		if err != nil {
			t.Fatalf("%s: produceEgern 失败: %v", c.name, err)
		}
		if c.cipher != nil && !strings.Contains(string(egernDoc), "security: "+c.want) {
			t.Errorf("%s: egern 产物应含 security: %s，实际 %s", c.name, c.want, egernDoc)
		}
	}
}

// TestUppercaseSocks5TypeStaysSocks5 锁定 Loon/QX 的 socks5 类型判断不区分大小写：
// 生产解析层虽会把 type 归一成小写，producer 自身判据也不得依赖该前提。
func TestUppercaseSocks5TypeStaysSocks5(t *testing.T) {
	p := model.Normalize(map[string]any{"name": "s", "type": "SOCKS5", "server": "1.2.3.4", "port": 1080})
	line, ok := loonLine(p)
	if !ok || !strings.HasPrefix(line, "s = Socks5,") {
		t.Fatalf("Loon 大写 SOCKS5 仍应输出 Socks5 类型，实际 ok=%v line=%q", ok, line)
	}
	line, ok = qxLine(p)
	if !ok || !strings.HasPrefix(line, "socks5=") {
		t.Fatalf("QX 大写 SOCKS5 应输出 socks5= 行，实际 ok=%v line=%q", ok, line)
	}
}