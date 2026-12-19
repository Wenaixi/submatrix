package producer_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/goccy/go-yaml"

	"github.com/Wenaixi/submatrix/converter/model"
	"github.com/Wenaixi/submatrix/converter/producer"
)

// egernProxies 解析 Egern 产物并要求它是 `proxies:` 列表。
//
// 旧实现把 Surge 行式文本直接写进 .yaml：goccy 只能解析出一个多行字符串标量，
// 根本没有 proxies 键。这个断言就是那个缺陷的最小复现。
func egernProxies(t *testing.T, out []byte) []any {
	t.Helper()
	var doc map[string]any
	if err := yaml.Unmarshal(out, &doc); err != nil {
		t.Fatalf("Egern 产物必须是合法 YAML 对象: %v\n%s", err, out)
	}
	raw, ok := doc["proxies"]
	if !ok {
		t.Fatalf("Egern 产物缺 proxies 键（旧实现会解析成单个字符串标量）:\n%s", out)
	}
	list, ok := raw.([]any)
	if !ok {
		t.Fatalf("proxies 必须是列表，得到 %T:\n%s", raw, out)
	}
	return list
}

// egernObject 取列表项里唯一的协议键与字段对象。
func egernObject(t *testing.T, item any) (string, map[string]any) {
	t.Helper()
	obj, ok := item.(map[string]any)
	if !ok {
		t.Fatalf("列表项必须是 map，得到 %T: %v", item, item)
	}
	if len(obj) != 1 {
		t.Fatalf("列表项必须恰好一个协议键，得到 %d 个: %v", len(obj), obj)
	}
	for proto, fields := range obj {
		fm, ok := fields.(map[string]any)
		if !ok {
			t.Fatalf("协议 %q 的值必须是字段 map，得到 %T: %v", proto, fields, fields)
		}
		return proto, fm
	}
	return "", nil
}

func TestProduceEgern(t *testing.T) {
	out, err := producer.Produce(mixedNodes(), "Egern", producer.Options{DeleteUnderscoreFields: true})
	if err != nil {
		t.Fatalf("输出失败: %v", err)
	}
	list := egernProxies(t, out)
	if len(list) != 2 {
		t.Fatalf("节点数 = %d, want 2:\n%s", len(list), out)
	}
	want := map[string]bool{"shadowsocks": true, "trojan": true}
	for _, item := range list {
		proto, fm := egernObject(t, item)
		if !want[proto] {
			t.Errorf("协议键 = %q, want shadowsocks/trojan", proto)
		}
		if fm["name"] == nil || fm["server"] == nil || fm["port"] == nil {
			t.Errorf("%s 缺 name/server/port: %v", proto, fm)
		}
	}
}

// 名称含 ": "、以 @ 开头、含换行/井号时，YAML 结构必须完好且值可原样读回。
// 这是行式实现最危险的注入面，换成对象后由 YAML 引号规则保证。
func TestEgernNameAndSecretsStayInStructure(t *testing.T) {
	cases := []struct{ name, password string }{
		{"HK: 01@edge", "pw"},
		{"@leading-at", "pw"},
		{"good\nss://pwned@evil:1#x", "pw, sni=attacker.com"},
		{"hash # name", "p@ss: word"},
	}
	for _, c := range cases {
		p := model.Normalize(map[string]any{
			"name": c.name, "type": "trojan", "server": "1.2.3.4", "port": 443,
			"password": c.password,
		})
		out, err := producer.Produce([]model.Proxy{p}, "Egern", producer.Options{DeleteUnderscoreFields: true})
		if err != nil {
			t.Fatalf("[%q] 输出失败: %v", c.name, err)
		}
		list := egernProxies(t, out)
		if len(list) != 1 {
			t.Fatalf("[%q] 节点数 = %d, want 1:\n%s", c.name, len(list), out)
		}
		_, fm := egernObject(t, list[0])
		if fm["name"] != c.name {
			t.Errorf("名称被 YAML 结构破坏: got %q, want %q", fm["name"], c.name)
		}
		if fm["password"] != c.password {
			t.Errorf("密码被改写: got %q, want %q", fm["password"], c.password)
		}
	}
}

func TestEgernProtocolKeys(t *testing.T) {
	base := func(extra map[string]any) map[string]any {
		m := map[string]any{"name": "n", "server": "1.2.3.4", "port": 443}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	cases := []struct {
		name string
		raw  map[string]any
		want string
	}{
		{"ss", base(map[string]any{"type": "ss", "cipher": "chacha20-ietf-poly1305", "password": "pw"}), "shadowsocks"},
		{"vmess", base(map[string]any{"type": "vmess", "uuid": "u"}), "vmess"},
		{"vless", base(map[string]any{"type": "vless", "uuid": "u"}), "vless"},
		{"trojan", base(map[string]any{"type": "trojan", "password": "pw"}), "trojan"},
		{"hysteria2", base(map[string]any{"type": "hysteria2", "password": "pw"}), "hysteria2"},
		{"tuic", base(map[string]any{"type": "tuic", "uuid": "u", "password": "pw"}), "tuic"},
		{"http", base(map[string]any{"type": "http"}), "http"},
		{"https", base(map[string]any{"type": "http", "tls": true}), "https"},
		{"socks5", base(map[string]any{"type": "socks5"}), "socks5"},
		{"anytls", base(map[string]any{"type": "anytls", "password": "pw"}), "anytls"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out, err := producer.Produce([]model.Proxy{model.Normalize(c.raw)}, "Egern", producer.Options{DeleteUnderscoreFields: true})
			if err != nil {
				t.Fatalf("输出失败: %v", err)
			}
			list := egernProxies(t, out)
			if len(list) != 1 {
				t.Fatalf("节点数 = %d, want 1:\n%s", len(list), out)
			}
			proto, _ := egernObject(t, list[0])
			if proto != c.want {
				t.Errorf("协议键 = %q, want %q", proto, c.want)
			}
		})
	}
}

// ss 的 simple-obfs 在 Egern 对象里是 obfs / obfs_host / obfs_uri 三个字段。
func TestEgernSSObfsFields(t *testing.T) {
	p := model.Normalize(map[string]any{
		"name": "SS-OBFS", "type": "ss", "server": "1.2.3.4", "port": 8388,
		"cipher": "aes-128-gcm", "password": "pw",
		"plugin":      "obfs",
		"plugin-opts": map[string]any{"mode": "tls", "host": "cdn.example.com", "path": "/obfs"},
	})
	out, err := producer.Produce([]model.Proxy{p}, "Egern", producer.Options{DeleteUnderscoreFields: true})
	if err != nil {
		t.Fatalf("输出失败: %v", err)
	}
	list := egernProxies(t, out)
	_, fm := egernObject(t, list[0])
	if fm["obfs"] != "tls" || fm["obfs_host"] != "cdn.example.com" {
		t.Errorf("obfs 字段 = %v / %v，want tls / cdn.example.com", fm["obfs"], fm["obfs_host"])
	}
	if fm["obfs_uri"] != "/obfs" {
		t.Errorf("obfs_uri = %v, want /obfs", fm["obfs_uri"])
	}
	if fm["method"] != "aes-128-gcm" {
		t.Errorf("method = %v", fm["method"])
	}
}

// hysteria2 在 Egern 里用 auth 而不是 password。
func TestEgernHysteria2Auth(t *testing.T) {
	p := model.Normalize(map[string]any{
		"name": "HY2", "type": "hysteria2", "server": "1.2.3.4", "port": 443,
		"password": "pw", "sni": "a.com",
	})
	out, err := producer.Produce([]model.Proxy{p}, "Egern", producer.Options{DeleteUnderscoreFields: true})
	if err != nil {
		t.Fatalf("输出失败: %v", err)
	}
	list := egernProxies(t, out)
	_, fm := egernObject(t, list[0])
	if fm["auth"] != "pw" {
		t.Errorf("auth = %v, want pw", fm["auth"])
	}
	if _, has := fm["password"]; has {
		t.Errorf("hysteria2 不应保留 password: %v", fm)
	}
	if fm["sni"] != "a.com" {
		t.Errorf("sni = %v, want a.com", fm["sni"])
	}
}

// vmess + ws + tls 的传输层收进 transport.wss。
func TestEgernVmessWSTransport(t *testing.T) {
	p := model.Normalize(map[string]any{
		"name": "VM-WS", "type": "vmess", "server": "1.2.3.4", "port": 443,
		"uuid": "u", "tls": true, "sni": "a.com", "network": "ws",
		"ws-opts": map[string]any{
			"path": "/ws", "headers": map[string]any{"Host": "h.example.com"},
		},
	})
	out, err := producer.Produce([]model.Proxy{p}, "Egern", producer.Options{DeleteUnderscoreFields: true})
	if err != nil {
		t.Fatalf("输出失败: %v", err)
	}
	list := egernProxies(t, out)
	_, fm := egernObject(t, list[0])
	tr, ok := fm["transport"].(map[string]any)
	if !ok {
		t.Fatalf("缺 transport: %v", fm)
	}
	wss, ok := tr["wss"].(map[string]any)
	if !ok {
		t.Fatalf("tls 下 ws 应为 wss: %v", tr)
	}
	if wss["path"] != "/ws" || wss["sni"] != "a.com" {
		t.Errorf("wss = %v", wss)
	}
	headers, _ := wss["headers"].(map[string]any)
	if headers["Host"] != "h.example.com" {
		t.Errorf("headers = %v", headers)
	}
}

// REALITY 在 Egern 里有自己的 reality 对象，不能再整条跳过。
func TestEgernRealityFields(t *testing.T) {
	cases := []struct {
		name string
		raw  map[string]any
		path []string
	}{
		{
			name: "vless tcp 写在 transport.tls",
			raw: map[string]any{
				"name": "R-VLESS", "type": "vless", "server": "1.2.3.4", "port": 443,
				"uuid": "u", "tls": true, "sni": "a.com",
				"reality-opts": map[string]any{"public-key": "PBK", "short-id": "sid"},
			},
			path: []string{"transport", "tls", "reality"},
		},
		{
			name: "trojan 写在顶层",
			raw: map[string]any{
				"name": "R-TROJAN", "type": "trojan", "server": "1.2.3.4", "port": 443,
				"password":     "pw",
				"reality-opts": map[string]any{"public-key": "PBK", "short-id": "sid"},
			},
			path: []string{"reality"},
		},
		{
			name: "vmess grpc 写在 transport.grpc",
			raw: map[string]any{
				"name": "R-GRPC", "type": "vmess", "server": "1.2.3.4", "port": 443,
				"uuid": "u", "network": "grpc",
				"grpc-opts":    map[string]any{"grpc-service-name": "svc"},
				"reality-opts": map[string]any{"public-key": "PBK", "short-id": "sid"},
			},
			path: []string{"transport", "grpc", "reality"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out, err := producer.Produce([]model.Proxy{model.Normalize(c.raw)}, "Egern", producer.Options{DeleteUnderscoreFields: true})
			if err != nil {
				t.Fatalf("输出失败: %v", err)
			}
			list := egernProxies(t, out)
			if len(list) != 1 {
				t.Fatalf("节点数 = %d, want 1:\n%s", len(list), out)
			}
			_, fm := egernObject(t, list[0])
			cur := any(fm)
			for _, k := range c.path {
				mm, ok := cur.(map[string]any)
				if !ok {
					t.Fatalf("路径 %v 在 %q 处断了: %v", c.path, k, fm)
				}
				cur = mm[k]
			}
			reality, ok := cur.(map[string]any)
			if !ok {
				t.Fatalf("缺 reality 对象: %v", fm)
			}
			if reality["public_key"] != "PBK" || reality["short_id"] != "sid" {
				t.Errorf("reality = %v, want public_key=PBK short_id=sid", reality)
			}
		})
	}
}

// hysteria2 的 salamander 混淆在 Egern 里可表达；其它混淆仍整条跳过。
func TestEgernHysteria2Obfs(t *testing.T) {
	salamander := model.Normalize(map[string]any{
		"name": "HY2-SALAMANDER", "type": "hysteria2", "server": "1.2.3.4", "port": 443,
		"password": "pw", "obfs": "salamander", "obfs-password": "pw2",
	})
	out, err := producer.Produce([]model.Proxy{salamander}, "Egern", producer.Options{DeleteUnderscoreFields: true})
	if err != nil {
		t.Fatalf("输出失败: %v", err)
	}
	list := egernProxies(t, out)
	if len(list) != 1 {
		t.Fatalf("salamander 应输出 1 个节点，得到 %d:\n%s", len(list), out)
	}
	_, fm := egernObject(t, list[0])
	if fm["obfs"] != "salamander" || fm["obfs_password"] != "pw2" {
		t.Errorf("obfs = %v / %v, want salamander / pw2", fm["obfs"], fm["obfs_password"])
	}

	other := model.Normalize(map[string]any{
		"name": "HY2-XPLUS", "type": "hysteria2", "server": "1.2.3.4", "port": 443,
		"password": "pw", "obfs": "xplus", "obfs-password": "pw2",
	})
	out, err = producer.Produce([]model.Proxy{other}, "Egern", producer.Options{DeleteUnderscoreFields: true})
	if err != nil {
		t.Fatalf("输出失败: %v", err)
	}
	if list := egernProxies(t, out); len(list) != 0 {
		t.Errorf("无法表达的 hysteria2 混淆应跳过，得到 %d 个:\n%s", len(list), out)
	}
}

// http/https 的 headers 必须原样带进 Egern 对象（官方 hasHeaders）。
func TestEgernHTTPHeaders(t *testing.T) {
	p := model.Normalize(map[string]any{
		"name": "HTTP-H", "type": "http", "server": "1.2.3.4", "port": 8080,
		"headers": map[string]any{"Host": "h.example.com", "X-Test": "1"},
	})
	out, err := producer.Produce([]model.Proxy{p}, "Egern", producer.Options{DeleteUnderscoreFields: true})
	if err != nil {
		t.Fatalf("输出失败: %v", err)
	}
	list := egernProxies(t, out)
	if len(list) != 1 {
		t.Fatalf("节点数 = %d, want 1:\n%s", len(list), out)
	}
	_, fm := egernObject(t, list[0])
	headers, _ := fm["headers"].(map[string]any)
	if headers["X-Test"] != "1" || headers["Host"] != "h.example.com" {
		t.Errorf("headers = %v", headers)
	}
}

// 官方 egern.js 映射 wireguard / ssh / snell，Go 侧同样必须产出对应字段。
func TestEgernExtraProtocols(t *testing.T) {
	cases := []struct {
		name  string
		raw   map[string]any
		proto string
		want  map[string]any
	}{
		{
			name: "wireguard",
			raw: map[string]any{
				"type": "wireguard", "name": "WG", "server": "1.2.3.4", "port": 51820,
				"ip": "172.16.0.2", "ipv6": "2606:4700::1/128",
				"private-key": "priv", "public-key": "pub", "preshared-key": "ps",
				"reserved": "0 / 1 / 2", "dns": "1.1.1.1, 8.8.8.8",
				"mtu": 1280, "keepalive": 25,
			},
			proto: "wireguard",
			want: map[string]any{
				"local_ipv4": "172.16.0.2/32", "local_ipv6": "2606:4700::1/128",
				"private_key": "priv", "peer_public_key": "pub", "preshared_key": "ps",
				"reserved": []any{"0", "1", "2"}, "dns_servers": []any{"1.1.1.1", "8.8.8.8"},
				"mtu": 1280, "keepalive": 25,
			},
		},
		{
			name: "ssh",
			raw: map[string]any{
				"type": "ssh", "name": "SSH", "server": "1.2.3.4", "port": 22,
				"username": "root", "password": "pw", "private-key": "PK", "host-key": "HK",
			},
			proto: "ssh",
			want: map[string]any{
				"username": "root", "password": "pw", "private_key": "PK", "host_keys": "HK",
			},
		},
		{
			name: "snell",
			raw: map[string]any{
				"type": "snell", "name": "SN", "server": "1.2.3.4", "port": 8388,
				"psk": "psk", "version": 3, "reuse": true, "udp": true,
				"obfs-opts": map[string]any{"mode": "http", "host": "h.example.com"},
			},
			proto: "snell",
			want: map[string]any{
				"psk": "psk", "version": 3, "reuse": true,
				"obfs": "http", "obfs_host": "h.example.com", "udp_relay": true,
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out, err := producer.Produce([]model.Proxy{model.Normalize(c.raw)}, "Egern", producer.Options{DeleteUnderscoreFields: true})
			if err != nil {
				t.Fatalf("输出失败: %v", err)
			}
			list := egernProxies(t, out)
			if len(list) != 1 {
				t.Fatalf("节点数 = %d, want 1:\n%s", len(list), out)
			}
			proto, fm := egernObject(t, list[0])
			if proto != c.proto {
				t.Fatalf("协议键 = %q, want %q", proto, c.proto)
			}
			for k, want := range c.want {
				if got := fm[k]; fmt.Sprint(got) != fmt.Sprint(want) {
					t.Errorf("%s = %#v, want %#v（节点 %v）", k, got, want, fm)
				}
			}
		})
	}
}

func TestProduceSurgeMacOutputsMihomo(t *testing.T) {
	// 官方 SurgeMac 用 mihomo 支援 Surge 不支持的协议，因此产物是 mihomo 配置
	out, err := producer.Produce(mixedNodes(), "SurgeMac", producer.Options{DeleteUnderscoreFields: true})
	if err != nil {
		t.Fatalf("输出失败: %v", err)
	}
	body := string(out)
	if !strings.Contains(body, "proxies:") {
		t.Fatalf("SurgeMac 应输出 mihomo 配置:\n%s", body)
	}
	if !strings.Contains(body, "HK-01") {
		t.Fatalf("节点丢失:\n%s", body)
	}
}

func TestAllOfficialProducersRegistered(t *testing.T) {
	// 官方 producers/index.js 里的全部目标名都应能解析
	targets := []string{
		"qx", "QX", "QuantumultX",
		"surge", "Surge", "SurgeMac",
		"Loon", "Clash", "clash",
		"meta", "clashmeta", "clash.meta", "Clash.Meta", "ClashMeta", "mihomo", "Mihomo",
		"uri", "URI", "v2", "v2ray", "V2Ray",
		"json", "JSON", "stash", "Stash",
		"shadowrocket", "Shadowrocket", "ShadowRocket",
		"surfboard", "Surfboard",
		"singbox", "sing-box",
		"egern", "Egern",
	}
	for _, target := range targets {
		if _, err := producer.Produce(mixedNodes(), target, producer.Options{}); err != nil {
			t.Errorf("目标 %q 未注册或出错: %v", target, err)
		}
	}
}

// 官方 egern.js 收口：hy2 bandwidth、vless flow 仅 tcp、http1 method、
// tuic token 拒绝、trojan 传输层白名单。
func TestEgernOfficialParity(t *testing.T) {
	produce := func(t *testing.T, raw map[string]any) []any {
		t.Helper()
		m := map[string]any{"name": "n", "server": "1.2.3.4", "port": 443}
		for k, v := range raw {
			m[k] = v
		}
		out, err := producer.Produce([]model.Proxy{model.Normalize(m)}, "Egern", producer.Options{DeleteUnderscoreFields: true})
		if err != nil {
			t.Fatalf("输出失败: %v", err)
		}
		return egernProxies(t, out)
	}

	t.Run("hy2 up 归一为 bandwidth", func(t *testing.T) {
		list := produce(t, map[string]any{"type": "hysteria2", "password": "pw", "up": "100 Mbps"})
		if len(list) != 1 {
			t.Fatalf("节点数 = %d, want 1", len(list))
		}
		_, fm := egernObject(t, list[0])
		if got := fmt.Sprint(fm["bandwidth"]); got != "100" {
			t.Errorf("bandwidth = %v, want 100", fm["bandwidth"])
		}
		list = produce(t, map[string]any{"type": "hysteria2", "password": "pw"})
		_, fm = egernObject(t, list[0])
		if _, has := fm["bandwidth"]; has {
			t.Errorf("无 up 时不应输出 bandwidth: %v", fm)
		}
	})

	t.Run("vless flow 仅 tcp", func(t *testing.T) {
		for _, c := range []struct {
			network string
			want    bool
		}{{"", true}, {"tcp", true}, {"ws", false}, {"grpc", false}} {
			m := map[string]any{"type": "vless", "uuid": "u", "flow": "xtls-rprx-vision"}
			if c.network != "" {
				m["network"] = c.network
			}
			list := produce(t, m)
			if len(list) != 1 {
				t.Fatalf("network=%q 节点数 = %d, want 1", c.network, len(list))
			}
			_, fm := egernObject(t, list[0])
			if _, has := fm["flow"]; has != c.want {
				t.Errorf("network=%q flow 存在=%v, want %v（%v）", c.network, has, c.want, fm)
			}
		}
	})

	t.Run("http1 method", func(t *testing.T) {
		list := produce(t, map[string]any{
			"type": "vmess", "uuid": "u", "network": "http",
			"http-opts": map[string]any{"method": "GET", "path": []any{"/p"}},
		})
		if len(list) != 1 {
			t.Fatalf("节点数 = %d, want 1", len(list))
		}
		_, fm := egernObject(t, list[0])
		tr, _ := fm["transport"].(map[string]any)
		h1, _ := tr["http1"].(map[string]any)
		if h1["method"] != "GET" {
			t.Errorf("http1.method = %v, want GET（%v）", h1["method"], fm)
		}
	})

	t.Run("tuic token 整跳", func(t *testing.T) {
		if list := produce(t, map[string]any{"type": "tuic", "uuid": "u", "password": "pw", "token": "tk"}); len(list) != 0 {
			t.Errorf("带 token 的 tuic 应跳过，得到 %d 个", len(list))
		}
		if list := produce(t, map[string]any{"type": "tuic", "uuid": "u", "password": "pw"}); len(list) != 1 {
			t.Errorf("无 token 的 tuic 应保留，得到 %d 个", len(list))
		}
	})

	t.Run("trojan 传输层白名单", func(t *testing.T) {
		for _, c := range []struct {
			network string
			want    int
		}{{"", 1}, {"tcp", 1}, {"ws", 1}, {"http", 1}, {"grpc", 0}, {"h2", 0}} {
			m := map[string]any{"type": "trojan", "password": "pw"}
			if c.network != "" {
				m["network"] = c.network
			}
			if got := len(produce(t, m)); got != c.want {
				t.Errorf("trojan network=%q 节点数=%d, want %d", c.network, got, c.want)
			}
		}
	})
}
