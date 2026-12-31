package producer_test

import (
	"fmt"
	"testing"

	"github.com/goccy/go-yaml"

	"github.com/Wenaixi/submatrix/converter/model"
	"github.com/Wenaixi/submatrix/converter/producer"
)

func stashProduceAll(t *testing.T, opts producer.Options, raws ...map[string]any) []map[string]any {
	t.Helper()
	ps := make([]model.Proxy, 0, len(raws))
	for _, raw := range raws {
		ps = append(ps, model.Normalize(raw))
	}
	out, err := producer.Produce(ps, "Stash", opts)
	if err != nil {
		t.Fatalf("输出失败: %v", err)
	}
	var cfg struct {
		Proxies []map[string]any `yaml:"proxies"`
	}
	if err := yaml.Unmarshal(out, &cfg); err != nil {
		t.Fatalf("YAML 非法: %v\n%s", err, out)
	}
	return cfg.Proxies
}

func naiveRaw(extra map[string]any) map[string]any {
	raw := map[string]any{
		"name": "n", "type": "naive", "server": "1.2.3.4", "port": 443,
		"username": "u", "password": "pw",
	}
	for k, v := range extra {
		raw[k] = v
	}
	return raw
}

func naiveOne(t *testing.T, extra map[string]any) map[string]any {
	t.Helper()
	got := stashProduceAll(t, producer.Options{DeleteUnderscoreFields: true}, naiveRaw(extra))
	if len(got) != 1 {
		t.Fatalf("naive 节点应输出 1 个，实际 %d", len(got))
	}
	return got[0]
}

// TestStashNaiveProtocolAndQuic 锁定官方 stash.js/naive.js 的协议判定：
// protocol 非空优先（trim+lower，只认 https/quic），否则按 quic 真值判定；
// 有效时恒写 quic 并删除 protocol；非法 protocol 默认整条丢弃。
// 先能红：旧实现白名单不含 naive，所有 naive 节点都被静默丢弃。
func TestStashNaiveProtocolAndQuic(t *testing.T) {
	t.Run("没有 protocol 与 quic 时默认 https", func(t *testing.T) {
		got := naiveOne(t, nil)
		if v, ok := got["quic"].(bool); !ok || v {
			t.Errorf("缺省应写 quic:false，实际 %v(%T)", got["quic"], got["quic"])
		}
		if _, exists := got["protocol"]; exists {
			t.Errorf("protocol 应被删除，实际 %v", got["protocol"])
		}
	})

	cases := []struct {
		name  string
		extra map[string]any
		want  bool
	}{
		{"protocol https 优先于 quic true", map[string]any{"protocol": " HTTPS ", "quic": true}, false},
		{"protocol QUIC 归一为 true", map[string]any{"protocol": "QUIC"}, true},
		{"quic true", map[string]any{"quic": true}, true},
		{"quic 整数 1", map[string]any{"quic": 1}, true},
		{"quic 字符串 1", map[string]any{"quic": "1"}, true},
		{"quic 字符串 true", map[string]any{"quic": "true"}, true},
		{"quic 字符串 on", map[string]any{"quic": "on"}, true},
		{"quic 带空白大写 TRUE 不归一", map[string]any{"quic": " TRUE "}, false},
		{"quic yes 不认", map[string]any{"quic": "yes"}, false},
		{"quic 字符串 off", map[string]any{"quic": "off"}, false},
		{"quic false", map[string]any{"quic": false}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := naiveOne(t, tc.extra)
			if v, ok := got["quic"].(bool); !ok || v != tc.want {
				t.Errorf("quic 应输出 %v，实际 %v(%T)", tc.want, got["quic"], got["quic"])
			}
			if _, exists := got["protocol"]; exists {
				t.Errorf("protocol 应被删除，实际 %v", got["protocol"])
			}
		})
	}

	for _, raw := range []any{"http", "socks", "bogus", 0, true} {
		t.Run(fmt.Sprintf("非法 protocol %v 默认整条丢弃", raw), func(t *testing.T) {
			got := stashProduceAll(t, producer.Options{DeleteUnderscoreFields: true}, naiveRaw(map[string]any{"protocol": raw}))
			if len(got) != 0 {
				t.Fatalf("非法 protocol 默认应整条丢弃，实际 %d 个节点：%v", len(got), got)
			}
		})
	}

	t.Run("IncludeUnsupportedProxy 保留非法 protocol 且做其余归一", func(t *testing.T) {
		got := stashProduceAll(t, producer.Options{
			IncludeUnsupportedProxy: true, DeleteUnderscoreFields: true,
		}, naiveRaw(map[string]any{
			"protocol": "http", "uot": true, "quic-congestion-control": "cubic", "tls": true,
		}))
		if len(got) != 1 {
			t.Fatalf("IncludeUnsupportedProxy 应保留非法 protocol 的节点，实际 %d", len(got))
		}
		n := got[0]
		if n["protocol"] != "http" {
			t.Errorf("非法 protocol 应原样保留，实际 %v", n["protocol"])
		}
		if _, exists := n["quic"]; exists {
			t.Errorf("非法 protocol 不应写 quic，实际 %v", n["quic"])
		}
		if v, ok := n["udp-over-tcp"].(bool); !ok || !v {
			t.Errorf("uot 仍应归一为 udp-over-tcp:true，实际 %v", n["udp-over-tcp"])
		}
		if n["congestion-controller"] != "cubic" {
			t.Errorf("拥塞算法仍应迁移，实际 %v", n["congestion-controller"])
		}
		if _, exists := n["uot"]; exists {
			t.Errorf("uot 应被删除")
		}
		if _, exists := n["tls"]; exists {
			t.Errorf("naive 的 tls 仍应删除")
		}
	})
}

// TestStashNaiveUDPFlags 锁定官方 parseUdpFlag 口径：
// 字符串 trim+lower 后只认 true/1/on，其它含 yes/off 为 false；
// udp-over-tcp 优先于 uot（显式 false 也算存在），只归一原值非 null 的键；
// uot 恒删除，udp-over-tcp-version 原样保留。
// 先能红：旧实现把整个 naive 节点丢弃。
func TestStashNaiveUDPFlags(t *testing.T) {
	cases := []struct {
		name   string
		extra  map[string]any
		want   map[string]any
		absent []string
	}{
		{
			name:   "无 udp 不凭空写默认",
			extra:  nil,
			absent: []string{"udp", "udp-over-tcp", "uot"},
		},
		{
			name:  "udp 字符串 ON 归一为 true",
			extra: map[string]any{"udp": " ON "},
			want:  map[string]any{"udp": true},
		},
		{
			name:  "udp yes 按官方为 false 并显式写出",
			extra: map[string]any{"udp": "yes"},
			want:  map[string]any{"udp": false},
		},
		{
			name:  "udp 整数 1 为 true",
			extra: map[string]any{"udp": 1},
			want:  map[string]any{"udp": true},
		},
		{
			name:   "仅 uot 生成 udp-over-tcp",
			extra:  map[string]any{"uot": true},
			want:   map[string]any{"udp-over-tcp": true},
			absent: []string{"uot"},
		},
		{
			name:   "udp-over-tcp 显式 false 优先于 uot true",
			extra:  map[string]any{"udp-over-tcp": false, "uot": true},
			want:   map[string]any{"udp-over-tcp": false},
			absent: []string{"uot"},
		},
		{
			name:  "udp-over-tcp 字符串 yes 归一为 false",
			extra: map[string]any{"udp-over-tcp": "yes"},
			want:  map[string]any{"udp-over-tcp": false},
		},
		{
			name:   "uot 字符串 1 归一为 true 且保留版本",
			extra:  map[string]any{"uot": "1", "udp-over-tcp-version": 2},
			want:   map[string]any{"udp-over-tcp": true},
			absent: []string{"uot"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := naiveOne(t, tc.extra)
			for k, want := range tc.want {
				v, ok := got[k]
				if !ok {
					t.Errorf("缺键 %s（期望 %v）", k, want)
					continue
				}
				switch w := want.(type) {
				case bool:
					if b, ok := v.(bool); !ok || b != w {
						t.Errorf("%s 应为 %v，实际 %v(%T)", k, w, v, v)
					}
				}
			}
			for _, k := range tc.absent {
				if _, exists := got[k]; exists {
					t.Errorf("键 %s 应不存在，实际 %v", k, got[k])
				}
			}
		})
	}
	got := naiveOne(t, map[string]any{"uot": "1", "udp-over-tcp-version": 2})
	if fmt.Sprint(got["udp-over-tcp-version"]) != "2" {
		t.Errorf("udp-over-tcp-version 应原样保留，实际 %v", got["udp-over-tcp-version"])
	}
}

// TestStashNaiveCongestionController 锁定 congestion 迁移：
// 旧键非 null 且目标缺失才迁移（空串也算存在），目标已有值优先，旧键恒删。
// 先能红：旧实现把整个 naive 节点丢弃。
func TestStashNaiveCongestionController(t *testing.T) {
	cases := []struct {
		name    string
		extra   map[string]any
		wantKey bool
		wantVal any
	}{
		{"旧键迁移", map[string]any{"quic-congestion-control": "cubic"}, true, "cubic"},
		{"目标已有值优先", map[string]any{"quic-congestion-control": "cubic", "congestion-controller": "bbr"}, true, "bbr"},
		{"目标为空串也算已有值", map[string]any{"quic-congestion-control": "cubic", "congestion-controller": ""}, true, ""},
		{"旧键空串也迁移", map[string]any{"quic-congestion-control": ""}, true, ""},
		{"无旧键不新增目标", map[string]any{"quic": true}, false, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := naiveOne(t, tc.extra)
			if _, exists := got["quic-congestion-control"]; exists {
				t.Errorf("旧键 quic-congestion-control 必须删除")
			}
			v, exists := got["congestion-controller"]
			if exists != tc.wantKey {
				t.Fatalf("congestion-controller 存在=%v，期望 %v（实际 %v）", exists, tc.wantKey, v)
			}
			if tc.wantKey && v != tc.wantVal {
				t.Errorf("congestion-controller=%v，期望 %v", v, tc.wantVal)
			}
		})
	}
}

// TestStashNaiveExtraHeaders 锁定官方 parseNaiveHeaders：
// 对象透传（空对象也保留）；字符串按行/首冒号拆成 map，键大小写不敏感去重且最后一条
// 的原大小写与 trim 值胜出，无有效行则删字段，非对象非字符串也删字段。
// 先能红：旧实现把整个 naive 节点丢弃。
func TestStashNaiveExtraHeaders(t *testing.T) {
	t.Run("字符串转对象", func(t *testing.T) {
		got := naiveOne(t, map[string]any{"extra-headers": "X-A: 1\r\nX-B: 2"})
		headers, ok := got["extra-headers"].(map[string]any)
		if !ok {
			t.Fatalf("extra-headers 应转为对象，实际 %v(%T)", got["extra-headers"], got["extra-headers"])
		}
		if headers["X-A"] != "1" || headers["X-B"] != "2" {
			t.Errorf("解析结果不符，实际 %v", headers)
		}
	})
	t.Run("大小写去重最后胜出且保留原大小写与值内冒号", func(t *testing.T) {
		got := naiveOne(t, map[string]any{"extra-headers": "x-a: 1\nX-A: 2\nB: c:d"})
		headers, _ := got["extra-headers"].(map[string]any)
		if len(headers) != 2 {
			t.Fatalf("应去重为 2 个键，实际 %v", headers)
		}
		if headers["X-A"] != "2" {
			t.Errorf("重复键应保留最后的大小写 X-A 与值 2，实际 %v", headers)
		}
		if _, exists := headers["x-a"]; exists {
			t.Errorf("旧大小写键 x-a 应被删除")
		}
		if headers["B"] != "c:d" {
			t.Errorf("值内冒号应保留，实际 %v", headers["B"])
		}
	})
	t.Run("无效行跳过", func(t *testing.T) {
		got := naiveOne(t, map[string]any{"extra-headers": "no-colon\n: empty-name\nX: ok\n name : v"})
		headers, _ := got["extra-headers"].(map[string]any)
		if len(headers) != 2 || headers["X"] != "ok" || headers["name"] != "v" {
			t.Errorf("应只保留有效行，实际 %v", headers)
		}
	})
	for _, raw := range []any{"no-colon\n: bad", 5, []any{"X: 1"}} {
		t.Run(fmt.Sprintf("无有效内容或非对象非字符串删除字段 %v", raw), func(t *testing.T) {
			got := naiveOne(t, map[string]any{"extra-headers": raw})
			if _, exists := got["extra-headers"]; exists {
				t.Errorf("extra-headers 应被删除，实际 %v", got["extra-headers"])
			}
		})
	}
	t.Run("对象原样保留且空对象保留", func(t *testing.T) {
		got := naiveOne(t, map[string]any{"extra-headers": map[string]any{"X-A": "1"}})
		headers, ok := got["extra-headers"].(map[string]any)
		if !ok || headers["X-A"] != "1" {
			t.Errorf("对象应原样保留，实际 %v", got["extra-headers"])
		}
		got = naiveOne(t, map[string]any{"extra-headers": map[string]any{}})
		if _, ok := got["extra-headers"].(map[string]any); !ok {
			t.Errorf("空对象应保留，实际 %v(%T)", got["extra-headers"], got["extra-headers"])
		}
	})
}

// TestStashNaiveTLSAndOtherProtocolsUnaffected 锁定 tls 删除与不误伤其它协议。
// 先能红：旧实现把整个 naive 节点丢弃。
func TestStashNaiveTLSAndOtherProtocolsUnaffected(t *testing.T) {
	got := naiveOne(t, map[string]any{"tls": true, "sni": "n.example.com"})
	if _, exists := got["tls"]; exists {
		t.Errorf("naive 的 tls 应删除")
	}
	if got["sni"] != "n.example.com" {
		t.Errorf("TLS 字段 sni 应保留，实际 %v", got["sni"])
	}
	if _, exists := got["network"]; exists {
		t.Errorf("无 network 的 naive 不应凭空加 network")
	}

	ssr := stashProduceAll(t, producer.Options{DeleteUnderscoreFields: true}, map[string]any{
		"name": "ssr", "type": "ssr", "server": "1.2.3.4", "port": 8388,
		"cipher": "aes-256-cfb", "password": "pw", "protocol": "origin", "obfs": "plain",
	})
	if len(ssr) != 1 || ssr[0]["protocol"] != "origin" {
		t.Errorf("SSR 的 protocol 不应被 naive 归一触碰，实际 %v", ssr)
	}
}
