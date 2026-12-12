package parse

// 本文件锁定 ws-headers 的类型归一（proxy-config-01）。
//
// ws-headers 的唯一生产者是行式解析器，写入的是**字符串**
// （Surge / QuanX 的 `ws-headers=Host:cdn.example.com`）。
// 原样搬进 ws-opts.headers 会让 mihomo 加载 provider 时整份失败
// （cannot unmarshal !!str into map[string]string），不只是丢一个节点；
// 同时 utils.GenerateProxyKey 依赖 headers 的 map 形态取 Host，
// 字符串形态下 Host 不进指纹，同 IP 不同 CDN host 会被误判重复。

import "testing"

func TestNormalizeWsHeadersBecomesMap(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want map[string]string
	}{
		{"单 header", "Host:cdn.example.com", map[string]string{"Host": "cdn.example.com"}},
		{"多 header 用 | 分组", "Host:a.com|X-Real-IP:1.2.3.4", map[string]string{"Host": "a.com", "X-Real-IP": "1.2.3.4"}},
		{"无冒号按 Host", "cdn.example.com", map[string]string{"Host": "cdn.example.com"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := map[string]any{
				"type": "vmess", "server": "1.2.3.4", "port": 443, "uuid": "u",
				"network": "ws", "ws-headers": c.raw,
			}
			if !NormalizeNode(m) {
				t.Fatal("节点应判为有效")
			}
			opts, ok := m["ws-opts"].(map[string]any)
			if !ok {
				t.Fatalf("ws-opts 类型不符: %T", m["ws-opts"])
			}
			headers, ok := opts["headers"].(map[string]any)
			if !ok {
				t.Fatalf("ws-opts.headers 必须是 map（字符串形态会让客户端整份拒收）: %T", opts["headers"])
			}
			if len(headers) != len(c.want) {
				t.Fatalf("headers 数量不符: %v, want %v", headers, c.want)
			}
			for k, want := range c.want {
				if got := headers[k]; got != want {
					t.Errorf("headers[%q] = %v, want %v", k, got, want)
				}
			}
		})
	}
}

func TestNormalizeWsHeadersKeepsExistingMap(t *testing.T) {
	// 上游已经给了 ws-opts.headers 时，扁平字段只能补/覆盖，不得把整块丢掉。
	m := map[string]any{
		"type": "vmess", "server": "1.2.3.4", "port": 443, "uuid": "u",
		"ws-opts":    map[string]any{"path": "/x", "headers": map[string]any{"Host": "old", "X-Keep": "v"}},
		"ws-headers": "Host:new",
	}
	if !NormalizeNode(m) {
		t.Fatal("节点应判为有效")
	}
	opts := m["ws-opts"].(map[string]any)
	if opts["path"] != "/x" {
		t.Errorf("已有 ws-opts.path 被覆盖: %v", opts["path"])
	}
	headers := opts["headers"].(map[string]any)
	if headers["Host"] != "new" {
		t.Errorf("Host 应被扁平字段覆盖: %v", headers["Host"])
	}
	if headers["X-Keep"] != "v" {
		t.Errorf("已有 header 被丢弃: %v", headers)
	}
}
