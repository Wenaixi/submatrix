package producer_test

import (
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/converter/model"
	"github.com/Wenaixi/submatrix/converter/producer"
)

// converter-r1：Surge 的 http/socks5 分支必须按 tls 输出 TLS 形态。
//
// 此前只拼明文类型，TLS/SNI/证书校验全部丢失，客户端按明文连接 TLS 端口必然失败。
func TestSurgeHTTPAndSocks5TLS(t *testing.T) {
	base := map[string]any{
		"name": "PX", "server": "1.2.3.4", "port": 443,
		"username": "u", "password": "pw", "sni": "a.example.com",
		"skip-cert-verify": true,
	}
	cases := []struct {
		typ     string
		tls     bool
		want    []string
		notWant []string
	}{
		{"http", true,
			[]string{"https, 1.2.3.4, 443", "username=u", "password=pw", "sni=a.example.com", "skip-cert-verify=true"},
			[]string{"http, 1.2.3.4"}},
		{"http", false,
			[]string{"http, 1.2.3.4, 443", "username=u"},
			[]string{"https,", "sni=", "skip-cert-verify"}},
		{"socks5", true,
			[]string{"socks5-tls, 1.2.3.4, 443", "sni=a.example.com"},
			[]string{"socks5, 1.2.3.4"}},
		{"socks5", false,
			[]string{"socks5, 1.2.3.4, 443"},
			[]string{"socks5-tls"}},
	}
	for _, c := range cases {
		m := map[string]any{"type": c.typ, "tls": c.tls}
		for k, v := range base {
			m[k] = v
		}
		out, err := producer.Produce([]model.Proxy{model.Normalize(m)}, "Surge", producer.Options{})
		if err != nil {
			t.Fatalf("[%s tls=%v] Produce 失败: %v", c.typ, c.tls, err)
		}
		body := string(out)
		for _, w := range c.want {
			if !strings.Contains(body, w) {
				t.Errorf("[%s tls=%v] 缺 %q：%s", c.typ, c.tls, w, body)
			}
		}
		for _, nw := range c.notWant {
			if strings.Contains(body, nw) {
				t.Errorf("[%s tls=%v] 不应出现 %q：%s", c.typ, c.tls, nw, body)
			}
		}
	}
}

// converter-r2：grpc/http(h2)/xhttp 传输在行式产物中无法如实表达，
// 必须整条跳过（并计数），不能写成语法合法的裸 TCP 降级行。
func TestLineProducersSkipUnsupportedTransport(t *testing.T) {
	node := func(network string) model.Proxy {
		return model.Normalize(map[string]any{
			"name": "N-" + network, "type": "vmess", "server": "1.2.3.4", "port": 443,
			"uuid": "u", "tls": true, "network": network,
		})
	}
	for _, target := range []string{"Surge", "Loon", "QX"} {
		for _, network := range []string{"grpc", "http", "xhttp"} {
			out, err := producer.Produce([]model.Proxy{node(network)}, target, producer.Options{})
			if err != nil {
				t.Fatalf("[%s] %s Produce 失败: %v", target, network, err)
			}
			if strings.Contains(string(out), "N-"+network) {
				t.Errorf("[%s] %s 传输被写成降级行：%s", target, network, out)
			}
		}
		// tcp 与 ws 仍必须产出，防止守卫收得过宽。
		for _, network := range []string{"tcp", "ws"} {
			out, err := producer.Produce([]model.Proxy{node(network)}, target, producer.Options{})
			if err != nil {
				t.Fatalf("[%s] %s Produce 失败: %v", target, network, err)
			}
			if !strings.Contains(string(out), "N-"+network) {
				t.Errorf("[%s] %s 被误跳过：%s", target, network, out)
			}
		}
	}
}
