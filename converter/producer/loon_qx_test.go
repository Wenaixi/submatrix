package producer_test

import (
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/converter/model"
	"github.com/Wenaixi/submatrix/converter/parser"
	"github.com/Wenaixi/submatrix/converter/producer"
)

func mixedNodes() []model.Proxy {
	return []model.Proxy{
		model.Normalize(map[string]any{
			"name": "HK-01", "type": "ss", "server": "1.2.3.4", "port": 443,
			"cipher": "aes-128-gcm", "password": "pw", "udp": true,
		}),
		model.Normalize(map[string]any{
			"name": "JP-01", "type": "trojan", "server": "5.6.7.8", "port": 443,
			"password": "sec", "sni": "a.com",
		}),
	}
}

func TestProduceLoon(t *testing.T) {
	out, err := producer.Produce(mixedNodes(), "Loon", producer.Options{})
	if err != nil {
		t.Fatalf("输出失败: %v", err)
	}
	body := string(out)
	if !strings.Contains(body, "HK-01 = Shadowsocks,1.2.3.4,443,aes-128-gcm,pw") {
		t.Fatalf("SS 行格式错误:\n%s", body)
	}
	if !strings.Contains(body, "JP-01 = Trojan,5.6.7.8,443,sec") {
		t.Fatalf("Trojan 行格式错误:\n%s", body)
	}
	// 官方 loon.js:423：trojan 的 SNI 键是 tls-name（socks5 才是 sni）。
	if !strings.Contains(body, "tls-name=a.com") {
		t.Fatalf("Trojan 缺 tls-name:\n%s", body)
	}
}

// Loon 输出能被自家解析器读回
func TestLoonRoundTrip(t *testing.T) {
	out, err := producer.Produce(mixedNodes(), "Loon", producer.Options{})
	if err != nil {
		t.Fatalf("输出失败: %v", err)
	}
	back, err := parser.Parse(string(out))
	if err != nil {
		t.Fatalf("回读失败: %v", err)
	}
	if len(back) != 2 {
		t.Fatalf("回读节点数 = %d\n输出:\n%s", len(back), string(out))
	}
	if back[0].Name() != "HK-01" || back[0].Server() != "1.2.3.4" || back[0].Port() != 443 {
		t.Fatalf("SS 回读失真: %v", back[0].ToMap())
	}
	if back[0].GetString("cipher") != "aes-128-gcm" {
		t.Fatalf("cipher 回读失真: %q", back[0].GetString("cipher"))
	}
	if back[1].Type() != "trojan" || back[1].Name() != "JP-01" {
		t.Fatalf("Trojan 回读失真: %v", back[1].ToMap())
	}
	// 官方 trojan 的 SNI 键是 tls-name；解析器把它保留为同名字段。
	if back[1].GetString("tls-name") != "a.com" {
		t.Fatalf("tls-name 回读失真: %q", back[1].GetString("tls-name"))
	}
}

func TestProduceQX(t *testing.T) {
	out, err := producer.Produce(mixedNodes(), "QX", producer.Options{})
	if err != nil {
		t.Fatalf("输出失败: %v", err)
	}
	body := string(out)
	if !strings.Contains(body, "shadowsocks=1.2.3.4:443") {
		t.Fatalf("SS 行格式错误:\n%s", body)
	}
	if !strings.Contains(body, "method=aes-128-gcm") {
		t.Fatalf("缺 method:\n%s", body)
	}
	if !strings.Contains(body, "tag=HK-01") {
		t.Fatalf("缺 tag:\n%s", body)
	}
	if !strings.Contains(body, "trojan=5.6.7.8:443") {
		t.Fatalf("Trojan 行格式错误:\n%s", body)
	}
}

// QX 输出能被自家解析器读回
func TestQXRoundTrip(t *testing.T) {
	out, err := producer.Produce(mixedNodes(), "QX", producer.Options{})
	if err != nil {
		t.Fatalf("输出失败: %v", err)
	}
	back, err := parser.Parse(string(out))
	if err != nil {
		t.Fatalf("回读失败: %v", err)
	}
	if len(back) != 2 {
		t.Fatalf("回读节点数 = %d\n输出:\n%s", len(back), string(out))
	}
	if back[0].Type() != "ss" || back[0].Name() != "HK-01" {
		t.Fatalf("SS 回读失真: %v", back[0].ToMap())
	}
	if back[0].GetString("cipher") != "aes-128-gcm" {
		t.Fatalf("cipher 回读失真: %q", back[0].GetString("cipher"))
	}
	if back[1].Type() != "trojan" || back[1].Name() != "JP-01" {
		t.Fatalf("Trojan 回读失真: %v", back[1].ToMap())
	}
}

func TestProduceQXAliases(t *testing.T) {
	for _, target := range []string{"QX", "qx", "QuantumultX"} {
		out, err := producer.Produce(mixedNodes(), target, producer.Options{})
		if err != nil {
			t.Errorf("target %s 失败: %v", target, err)
			continue
		}
		if !strings.Contains(string(out), "shadowsocks=") {
			t.Errorf("target %s 输出异常", target)
		}
	}
}

// Loon 的 http/socks5 字段：官方 loon.js 的 sni / skip-cert-verify 不依赖 tls；
// HTTP 启用 TLS 时类型写 HTTPS（tls-profile/alpn 也仅 tls 时写）；
// Socks5 类型不变，键是 over-tls（取 tls 布尔值）、sni（不是 tls-name）。
func TestLoonHTTPAndSocks5TLS(t *testing.T) {
	base := map[string]any{
		"name": "PX", "server": "1.2.3.4", "port": 8080,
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
			[]string{"HTTPS,1.2.3.4,8080,u,pw", "sni=a.example.com", "skip-cert-verify=true"},
			[]string{"HTTP,", "over-tls"}},
		{"http", false,
			[]string{"HTTP,1.2.3.4,8080,u,pw", "sni=a.example.com", "skip-cert-verify=true"},
			[]string{"HTTPS,", "over-tls", "tls-profile", "alpn="}},
		{"socks5", true,
			[]string{"Socks5,1.2.3.4,8080,u,pw", "over-tls=true", "sni=a.example.com", "skip-cert-verify=true"},
			[]string{"tls-name", "HTTPS,"}},
		{"socks5", false,
			[]string{"Socks5,1.2.3.4,8080,u,pw", "over-tls=false", "sni=a.example.com", "skip-cert-verify=true"},
			[]string{"tls-name", "over-tls=true"}},
	}
	for _, c := range cases {
		m := map[string]any{"type": c.typ, "tls": c.tls}
		for k, v := range base {
			m[k] = v
		}
		out, err := producer.Produce([]model.Proxy{model.Normalize(m)}, "loon", producer.Options{})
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

// Loon 的 trojan ws 分支：transport=ws + path + host，且不追加 over-tls
// （trojan 的 TLS 是隐含的，官方 loon.js 也不输出 over-tls）。
func TestLoonTrojanWS(t *testing.T) {
	p := model.Normalize(map[string]any{
		"name": "TJ-WS", "type": "trojan", "server": "5.6.7.8", "port": 443,
		"password": "sec", "network": "ws", "tls": true,
		"ws-opts": map[string]any{
			"path":    "/ws",
			"headers": map[string]any{"Host": "cdn.example.com"},
		},
	})
	out, err := producer.Produce([]model.Proxy{p}, "loon", producer.Options{})
	if err != nil {
		t.Fatalf("Produce 失败: %v", err)
	}
	body := string(out)
	for _, w := range []string{"transport=ws", "path=/ws", "host=cdn.example.com"} {
		if !strings.Contains(body, w) {
			t.Errorf("缺 %q：%s", w, body)
		}
	}
	if strings.Contains(body, "over-tls") {
		t.Errorf("trojan 不应输出 over-tls：%s", body)
	}
}

// QX 的 trojan / anytls / http / socks5 在 TLS 时必须带 over-tls=true 与 tls-host，
// 否则客户端按明文连接。此前四类都缺 over-tls。
func TestQXOverTLSForTLSTypes(t *testing.T) {
	for _, typ := range []string{"trojan", "anytls", "http", "socks5"} {
		p := model.Normalize(map[string]any{
			"name": "TLS-NODE", "type": typ, "server": "5.6.7.8", "port": 443,
			"username": "u", "password": "pw", "tls": true, "sni": "a.example.com",
		})
		out, err := producer.Produce([]model.Proxy{p}, "qx", producer.Options{})
		if err != nil {
			t.Fatalf("[%s] Produce 失败: %v", typ, err)
		}
		body := string(out)
		if !strings.Contains(body, "over-tls=true") {
			t.Errorf("[%s] 缺 over-tls=true：%s", typ, body)
		}
		if !strings.Contains(body, "tls-host=a.example.com") {
			t.Errorf("[%s] 缺 tls-host：%s", typ, body)
		}
	}
}

// QX trojan ws 的两个分支：有 tls 写 obfs=wss，无 tls 写 obfs=ws，并带
// obfs-uri / obfs-host；ws 分支不得再追加 over-tls。
func TestQXTrojanWS(t *testing.T) {
	for _, tls := range []bool{true, false} {
		p := model.Normalize(map[string]any{
			"name": "TJ-WS", "type": "trojan", "server": "5.6.7.8", "port": 443,
			"password": "sec", "network": "ws", "tls": tls,
			"ws-opts": map[string]any{
				"path":    "/ws",
				"headers": map[string]any{"Host": "cdn.example.com"},
			},
		})
		out, err := producer.Produce([]model.Proxy{p}, "qx", producer.Options{})
		if err != nil {
			t.Fatalf("[tls=%v] Produce 失败: %v", tls, err)
		}
		body := string(out)
		wantObfs := "obfs=ws,"
		if tls {
			wantObfs = "obfs=wss"
		}
		if !strings.Contains(body, wantObfs) {
			t.Errorf("[tls=%v] 缺 %q：%s", tls, wantObfs, body)
		}
		for _, w := range []string{"obfs-uri=/ws", "obfs-host=cdn.example.com"} {
			if !strings.Contains(body, w) {
				t.Errorf("[tls=%v] 缺 %q：%s", tls, w, body)
			}
		}
		if strings.Contains(body, "over-tls") {
			t.Errorf("[tls=%v] ws 分支不应输出 over-tls：%s", tls, body)
		}
	}
}

// anytls 隐含 TLS：tls 字段缺省、true、false 三种输入都必须写 over-tls=true。
func TestQXAnytlsAlwaysOverTLS(t *testing.T) {
	cases := []map[string]any{
		{"name": "AT", "type": "anytls", "server": "5.6.7.8", "port": 443, "password": "pw"},
		{"name": "AT", "type": "anytls", "server": "5.6.7.8", "port": 443, "password": "pw", "tls": true},
		{"name": "AT", "type": "anytls", "server": "5.6.7.8", "port": 443, "password": "pw", "tls": false},
	}
	for _, m := range cases {
		out, err := producer.Produce([]model.Proxy{model.Normalize(m)}, "qx", producer.Options{})
		if err != nil {
			t.Fatalf("[tls=%v] Produce 失败: %v", m["tls"], err)
		}
		if !strings.Contains(string(out), "over-tls=true") {
			t.Errorf("[tls=%v] 缺 over-tls=true：%s", m["tls"], string(out))
		}
	}
}

// QX 的 vless flow 键是 vless-flow，不是 flow（官方 qx.js 与 sample.conf 均如此）。
func TestQXVlessFlowKey(t *testing.T) {
	p := model.Normalize(map[string]any{
		"name": "VLESS", "type": "vless", "server": "5.6.7.8", "port": 443,
		"uuid": "11111111-2222-3333-4444-555555555555", "flow": "xtls-rprx-vision",
	})
	out, err := producer.Produce([]model.Proxy{p}, "qx", producer.Options{})
	if err != nil {
		t.Fatalf("Produce 失败: %v", err)
	}
	body := string(out)
	if !strings.Contains(body, "vless-flow=xtls-rprx-vision") {
		t.Errorf("缺 vless-flow：%s", body)
	}
	if strings.Contains(body, ", flow=") {
		t.Errorf("仍输出旧键 flow=：%s", body)
	}
}

// Socks5 的 tfo 键是 tfo=，tls 时另带 tls-profile 与带引号的 alpn
// （官方 loon.js:780-786）；SNI 键仍是 sni=。
func TestLoonSocks5TLSProfileAlpnTFO(t *testing.T) {
	base := map[string]any{
		"name": "PX", "type": "socks5", "server": "1.2.3.4", "port": 8080,
		"username": "u", "password": "pw", "sni": "a.example.com",
		"client-fingerprint": "chrome", "alpn": []any{"h2", "http/1.1"}, "tfo": true,
	}
	for _, tls := range []bool{true, false} {
		m := map[string]any{"tls": tls}
		for k, v := range base {
			m[k] = v
		}
		out, err := producer.Produce([]model.Proxy{model.Normalize(m)}, "loon", producer.Options{})
		if err != nil {
			t.Fatalf("[tls=%v] Produce 失败: %v", tls, err)
		}
		body := string(out)
		for _, w := range []string{"sni=a.example.com", "tfo=true"} {
			if !strings.Contains(body, w) {
				t.Errorf("[tls=%v] 缺 %q：%s", tls, w, body)
			}
		}
		if strings.Contains(body, "tls-name") {
			t.Errorf("[tls=%v] socks5 不应使用 tls-name：%s", tls, body)
		}
		if tls {
			for _, w := range []string{"tls-profile=chrome", `alpn="h2,http/1.1"`} {
				if !strings.Contains(body, w) {
					t.Errorf("[tls=%v] 缺 %q：%s", tls, w, body)
				}
			}
		} else if strings.Contains(body, "tls-profile") || strings.Contains(body, "alpn=") {
			t.Errorf("[tls=%v] 非 tls 不应输出 tls-profile/alpn：%s", tls, body)
		}
	}
}

// 官方 qx.js 收口：tls-host 仅 tls、tls-verification 语义、fast-open/udp-relay、
// anytls 传输层白名单。
func TestQXOfficialParity(t *testing.T) {
	produce := func(t *testing.T, raw map[string]any) string {
		t.Helper()
		m := map[string]any{"name": "n", "server": "1.2.3.4", "port": 443}
		for k, v := range raw {
			m[k] = v
		}
		out, err := producer.Produce([]model.Proxy{model.Normalize(m)}, "qx", producer.Options{})
		if err != nil {
			t.Fatalf("输出失败: %v", err)
		}
		return string(out)
	}

	t.Run("trojan tls-host 仅 tls", func(t *testing.T) {
		if body := produce(t, map[string]any{"type": "trojan", "password": "pw", "sni": "a.com"}); strings.Contains(body, "tls-host") {
			t.Errorf("非 tls 不应输出 tls-host：%s", body)
		}
		body := produce(t, map[string]any{"type": "trojan", "password": "pw", "sni": "a.com", "tls": true})
		if !strings.Contains(body, "tls-host=a.com") {
			t.Errorf("tls 时应输出 tls-host：%s", body)
		}
	})

	t.Run("tls-verification 语义", func(t *testing.T) {
		cases := []struct {
			name string
			raw  map[string]any
			want string
		}{
			{"skip=true", map[string]any{"skip-cert-verify": true}, "tls-verification=false"},
			{"skip=false", map[string]any{"skip-cert-verify": false}, "tls-verification=true"},
			{"name 优先", map[string]any{"name-cert-verify": false, "skip-cert-verify": true}, "tls-verification=false"},
			{"都缺省", map[string]any{}, ""},
		}
		for _, c := range cases {
			m := map[string]any{"type": "trojan", "password": "pw", "tls": true}
			for k, v := range c.raw {
				m[k] = v
			}
			body := produce(t, m)
			if c.want == "" {
				if strings.Contains(body, "tls-verification") {
					t.Errorf("[%s] 不应输出 tls-verification：%s", c.name, body)
				}
				continue
			}
			if !strings.Contains(body, c.want) {
				t.Errorf("[%s] 缺 %q：%s", c.name, c.want, body)
			}
		}
	})

	t.Run("fast-open/udp-relay", func(t *testing.T) {
		body := produce(t, map[string]any{"type": "ss", "cipher": "aes-128-gcm", "password": "pw", "tfo": true, "udp": true})
		for _, w := range []string{"fast-open=true", "udp-relay=true"} {
			if !strings.Contains(body, w) {
				t.Errorf("缺 %q：%s", w, body)
			}
		}
		// 值存在即为 false 也要输出（官方 appendIfPresent 只看键存在）。
		body = produce(t, map[string]any{"type": "ss", "cipher": "aes-128-gcm", "password": "pw", "tfo": false, "udp": false})
		for _, w := range []string{"fast-open=false", "udp-relay=false"} {
			if !strings.Contains(body, w) {
				t.Errorf("缺 %q：%s", w, body)
			}
		}
	})

	t.Run("anytls 仅 tcp", func(t *testing.T) {
		for _, c := range []struct {
			network string
			want    bool
		}{{"", true}, {"tcp", true}, {"grpc", false}, {"ws", false}} {
			m := map[string]any{"type": "anytls", "password": "pw"}
			if c.network != "" {
				m["network"] = c.network
			}
			body := produce(t, m)
			if got := body != ""; got != c.want {
				t.Errorf("anytls network=%q 有输出=%v, want %v（%q）", c.network, got, c.want, body)
			}
		}
	})
}
