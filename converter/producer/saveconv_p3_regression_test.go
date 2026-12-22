package producer_test

import (
	"net/url"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/converter/model"
	"github.com/Wenaixi/submatrix/converter/producer"
)

// save-converter-3：YAML 反序列化得到的 alpn 是 []any，tuic URI 必须照样带出。
// 旧实现只认 []string，该分支对真实输入恒不命中，alpn 永远丢失。
func TestTUICURIALPNFromAnySlice(t *testing.T) {
	p := model.Normalize(map[string]any{
		"name": "tuic-alpn", "type": "tuic", "server": "1.2.3.4", "port": 443,
		"uuid": "11111111-2222-3333-4444-555555555555", "password": "pw",
		// YAML 解码的真实形态是 []any；第二项带空白，验证逐项 trim。
		"alpn": []any{"h3", " h2 "},
	})
	out, err := producer.Produce([]model.Proxy{p}, "URI", producer.Options{})
	if err != nil {
		t.Fatalf("Produce 失败: %v", err)
	}
	u, err := url.Parse(strings.TrimSpace(string(out)))
	if err != nil {
		t.Fatalf("URI 不合法: %v (%s)", err, out)
	}
	if got := u.Query().Get("alpn"); got != "h3,h2" {
		t.Errorf("[]any alpn 应输出 h3,h2，得到 %q（%s）", got, out)
	}
}

// save-converter-4：Surge 行式产物必须保留证书校验开关。
// ss/trojan/http/socks5 已输出，vmess、vless（tls 时）、hysteria2 曾整条丢失，
// 自签证书节点在 Surge 里连不上。
func TestSurgeSkipCertVerifyCoverage(t *testing.T) {
	base := func(typ string) map[string]any {
		m := map[string]any{"name": "SCV-" + typ, "type": typ, "server": "1.2.3.4", "port": 443}
		switch typ {
		case "vmess", "vless":
			m["uuid"] = "11111111-2222-3333-4444-555555555555"
		case "hysteria2":
			m["password"] = "pw"
		}
		return m
	}
	cases := []struct {
		typ   string
		extra map[string]any
		scv   bool
		want  bool
	}{
		{"vmess", map[string]any{"tls": true}, true, true},
		{"vmess", map[string]any{"tls": true}, false, false},
		{"vmess", map[string]any{"tls": false}, true, false}, // 无 TLS 时不输出
		{"vless", map[string]any{"tls": true}, true, true},
		{"vless", map[string]any{"tls": true}, false, false},
		{"vless", map[string]any{"tls": false}, true, false},
		{"hysteria2", map[string]any{"udp": true, "tfo": true}, true, true},
		{"hysteria2", map[string]any{}, false, false},
	}
	for _, c := range cases {
		m := base(c.typ)
		for k, v := range c.extra {
			m[k] = v
		}
		m["skip-cert-verify"] = c.scv
		out, err := producer.Produce([]model.Proxy{model.Normalize(m)}, "Surge", producer.Options{})
		if err != nil {
			t.Fatalf("[%s] Produce 失败: %v", c.typ, err)
		}
		line := string(out)
		if strings.TrimSpace(line) == "" {
			t.Fatalf("[%s scv=%v] 不应被跳过", c.typ, c.scv)
		}
		got := strings.Count(line, "skip-cert-verify")
		switch {
		case c.want && got != 1:
			t.Errorf("[%s scv=%v] 应恰好输出一次 skip-cert-verify，得到 %d 次：%s", c.typ, c.scv, got, line)
		case !c.want && got != 0:
			t.Errorf("[%s scv=%v] 不应输出 skip-cert-verify，得到 %d 次：%s", c.typ, c.scv, got, line)
		}
		if c.typ == "hysteria2" && (strings.Contains(line, "udp-relay") || strings.Contains(line, "tfo=")) {
			t.Errorf("[hysteria2] 不应带 TCP 专属参数：%s", line)
		}
	}
}
