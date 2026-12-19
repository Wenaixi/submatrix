package producer_test

import (
	"fmt"
	"testing"

	"github.com/goccy/go-yaml"

	"github.com/Wenaixi/submatrix/converter/model"
	"github.com/Wenaixi/submatrix/converter/producer"
)

// stashNode 产出单个 Stash 节点并解析回 map。
func stashNode(t *testing.T, raw map[string]any) map[string]any {
	t.Helper()
	out, err := producer.Produce([]model.Proxy{model.Normalize(raw)}, "Stash", producer.Options{DeleteUnderscoreFields: true})
	if err != nil {
		t.Fatalf("输出失败: %v", err)
	}
	var cfg struct {
		Proxies []map[string]any `yaml:"proxies"`
	}
	if err := yaml.Unmarshal(out, &cfg); err != nil {
		t.Fatalf("YAML 非法: %v\n%s", err, out)
	}
	if len(cfg.Proxies) != 1 {
		t.Fatalf("节点数 = %d, want 1:\n%s", len(cfg.Proxies), out)
	}
	return cfg.Proxies[0]
}

// TestStashFieldMapping 固化官方 stash.js 的字段约定。
//
// 这里只看「字段该在/该不在」，不断言具体编码类型：YAML 整数经 goccy
// 解码可能是 uint64 而不是 int，用 fmt.Sprint 比较可以避免把精力浪费在
// 类型差异上。
func TestStashFieldMapping(t *testing.T) {
	cases := []struct {
		name   string
		raw    map[string]any
		want   map[string]any
		absent []string
	}{
		{
			name: "hy2 password 转 auth 且 sni 不转 servername",
			raw: map[string]any{
				"type": "hysteria2", "name": "h", "server": "1.2.3.4", "port": 443,
				"password": "pw", "sni": "a.com",
			},
			want:   map[string]any{"auth": "pw", "sni": "a.com"},
			absent: []string{"password", "servername"},
		},
		{
			name: "vless sni 转 servername（与 vmess 同向）",
			raw: map[string]any{
				"type": "vless", "name": "v", "server": "1.2.3.4", "port": 443,
				"uuid": "u", "sni": "b.com",
			},
			want:   map[string]any{"servername": "b.com"},
			absent: []string{"sni"},
		},
		{
			name: "vmess sni 转 servername 且其它字段不误删",
			raw: map[string]any{
				"type": "vmess", "name": "m", "server": "1.2.3.4", "port": 443,
				"uuid": "u", "sni": "c.com",
			},
			want:   map[string]any{"servername": "c.com", "uuid": "u"},
			absent: []string{"sni"},
		},
		{
			name: "tuic 无 token 补 version 5 与缺省 alpn",
			raw: map[string]any{
				"type": "tuic", "name": "t", "server": "1.2.3.4", "port": 443,
				"uuid": "u", "password": "pw",
			},
			want: map[string]any{"version": 5, "alpn": []any{"h3"}},
		},
		{
			name: "tuic 有 token 不补 version",
			raw: map[string]any{
				"type": "tuic", "name": "t", "server": "1.2.3.4", "port": 443,
				"uuid": "u", "password": "pw", "token": "tk",
			},
			absent: []string{"version"},
		},
		{
			name: "trojan 删除隐含 tls 但保留密码",
			raw: map[string]any{
				"type": "trojan", "name": "tr", "server": "1.2.3.4", "port": 443,
				"password": "pw", "tls": true,
			},
			want:   map[string]any{"password": "pw"},
			absent: []string{"tls"},
		},
		{
			name: "hy2 删除隐含 tls",
			raw: map[string]any{
				"type": "hysteria2", "name": "h2", "server": "1.2.3.4", "port": 443,
				"password": "pw", "tls": true,
			},
			absent: []string{"tls"},
		},
		{
			name: "anytls 删除隐含 tls",
			raw: map[string]any{
				"type": "anytls", "name": "a", "server": "1.2.3.4", "port": 443,
				"password": "pw", "tls": true,
			},
			absent: []string{"tls"},
		},
		{
			name: "ss 非隐含协议保留 tls 与其它字段",
			raw: map[string]any{
				"type": "ss", "name": "s", "server": "1.2.3.4", "port": 443,
				"cipher": "aes-128-gcm", "password": "pw", "tls": true, "udp": true,
			},
			want: map[string]any{
				"tls": true, "password": "pw", "udp": true, "cipher": "aes-128-gcm",
			},
		},
		{
			name: "wireguard 两个键同时写",
			raw: map[string]any{
				"type": "wireguard", "name": "wg", "server": "1.2.3.4", "port": 51820,
				"private-key": "pk", "public-key": "pub",
				"keepalive": 25, "preshared-key": "ps",
			},
			want: map[string]any{
				"keepalive": 25, "persistent-keepalive": 25,
				"preshared-key": "ps", "pre-shared-key": "ps",
			},
		},
		{
			name: "wireguard 反向来源也补齐",
			raw: map[string]any{
				"type": "wireguard", "name": "wg2", "server": "1.2.3.4", "port": 51820,
				"private-key": "pk", "public-key": "pub",
				"persistent-keepalive": 30, "pre-shared-key": "ps2",
			},
			want: map[string]any{
				"keepalive": 30, "persistent-keepalive": 30,
				"preshared-key": "ps2", "pre-shared-key": "ps2",
			},
		},
		{
			name: "hysteria alpn 与 down/up 归一",
			raw: map[string]any{
				"type": "hysteria", "name": "hy", "server": "1.2.3.4", "port": 443,
				"alpn": "h2", "down": "100 Mbps", "up": 50,
			},
			want: map[string]any{
				"alpn": []any{"h2"}, "down-speed": "100", "up-speed": "50",
			},
			absent: []string{"down", "up"},
		},
		{
			name: "hy2 down/up 同样归一为 down-speed/up-speed",
			raw: map[string]any{
				"type": "hysteria2", "name": "h2", "server": "1.2.3.4", "port": 443,
				"password": "pw", "down": "100 Mbps", "up": 50,
			},
			want:   map[string]any{"down-speed": "100", "up-speed": "50"},
			absent: []string{"down", "up"},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := stashNode(t, c.raw)
			if m["name"] != c.raw["name"] || m["server"] != c.raw["server"] {
				t.Errorf("基础字段被误删: %v", m)
			}
			if _, ok := m["port"]; !ok {
				t.Errorf("port 被误删: %v", m)
			}
			for k, want := range c.want {
				if got := m[k]; fmt.Sprint(got) != fmt.Sprint(want) {
					t.Errorf("%s = %#v, want %#v（节点 %v）", k, got, want, m)
				}
			}
			for _, k := range c.absent {
				if _, ok := m[k]; ok {
					t.Errorf("%s 应被删除: %v", k, m)
				}
			}
		})
	}
}
