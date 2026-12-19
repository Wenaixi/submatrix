package producer

import (
	"net/url"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/converter/model"
)

func TestR3NumericStringTypes(t *testing.T) {
	cases := []struct {
		v    any
		want string
	}{
		{uint8(1), "1"}, {uint16(2), "2"}, {uint32(3), "3"}, {uint64(4), "4"},
		{int8(5), "5"}, {int16(6), "6"}, {int32(7), "7"}, {int64(8), "8"},
		{float32(9), "9"}, {float64(10), "10"},
		{float64(1.5), ""}, {map[string]any{"a": 1}, ""},
	}
	for _, tc := range cases {
		if got := numericString(tc.v); got != tc.want {
			t.Errorf("numericString(%T %v)=%q，want %q", tc.v, tc.v, got, tc.want)
		}
	}
}

func TestR3ShortIDInvalidSkippedEverywhere(t *testing.T) {
	badSids := []any{map[string]any{"a": "b"}, -1, int64(-1), "-1", 1.5, []any{"x"}}
	targets := []string{"surge", "loon", "qx", "sing-box", "stash", "egern", "mihomo", "URI", "JSON"}
	for _, sid := range badSids {
		p := model.Normalize(map[string]any{
			"name": "BAD-SID", "type": "vless", "server": "1.2.3.4", "port": 443,
			"uuid": "u", "tls": true, "security": "reality",
			"reality-opts": map[string]any{"public-key": "PBK", "short-id": sid},
		})
		for _, target := range targets {
			out, err := Produce([]model.Proxy{p}, target, Options{DeleteUnderscoreFields: true})
			if err != nil {
				t.Fatalf("[sid=%v %s] Produce 失败: %v", sid, target, err)
			}
			if strings.Contains(string(out), "BAD-SID") || strings.Contains(string(out), "1.2.3.4") {
				t.Errorf("[sid=%T %v %s] 非法 short-id 应整条跳过: %s", sid, sid, target, out)
			}
		}
	}
	// 对照：合法字符串与数值 sid 仍正常输出到能表达 REALITY 的目标。
	for _, sid := range []any{"abcd12", uint64(1234), int16(12)} {
		p := model.Normalize(map[string]any{
			"name": "GOOD-SID", "type": "vless", "server": "1.2.3.4", "port": 443,
			"uuid": "u", "tls": true, "security": "reality",
			"reality-opts": map[string]any{"public-key": "PBK", "short-id": sid},
		})
		for _, target := range []string{"sing-box", "URI", "mihomo"} {
			out, err := Produce([]model.Proxy{p}, target, Options{DeleteUnderscoreFields: true})
			if err != nil {
				t.Fatalf("[sid=%v %s] Produce 失败: %v", sid, target, err)
			}
			if !strings.Contains(string(out), "GOOD-SID") {
				t.Errorf("[sid=%v %s] 合法 short-id 不应被误杀: %s", sid, target, out)
			}
		}
	}
}

func TestR3MihomoPluginOptsTLSString(t *testing.T) {
	p := model.Normalize(map[string]any{
		"name": "SS-TLS-STR", "type": "ss", "server": "1.2.3.4", "port": 8388,
		"cipher": "aes-128-gcm", "password": "pw", "plugin": "obfs",
		"plugin-opts": map[string]any{"mode": "tls", "host": "cdn.example.com", "tls": "true"},
	})
	for _, target := range []string{"surge", "loon", "qx", "sing-box", "stash", "egern", "mihomo"} {
		out, err := Produce([]model.Proxy{p}, target, Options{DeleteUnderscoreFields: true})
		if err != nil {
			t.Fatalf("[%s] Produce 失败: %v", target, err)
		}
		if strings.Contains(string(out), "SS-TLS-STR") || strings.Contains(string(out), `tls: "true"`) {
			t.Errorf("[%s] plugin-opts.tls 字符串应整跳/无字符串 tls: %s", target, out)
		}
	}
	// sanitize 递归路径：直接调用也不得留下非布尔 tls。
	m := sanitizeMihomoProxy(map[string]any{
		"name": "n1", "type": "ss",
		"plugin-opts": map[string]any{"mode": "tls", "tls": "true"},
		"outer":       map[string]any{"plugin-opts": map[string]any{"tls": "true", "mode": "tls"}},
	}, Options{DeleteUnderscoreFields: true})
	po, _ := m["plugin-opts"].(map[string]any)
	if _, bad := po["tls"]; bad {
		t.Error("sanitize 后 plugin-opts.tls 字符串应被删")
	}
	outer, _ := m["outer"].(map[string]any)
	inner, _ := outer["plugin-opts"].(map[string]any)
	if _, bad := inner["tls"]; bad {
		t.Error("sanitize 递归后嵌套 plugin-opts.tls 字符串应被删")
	}
}

func TestR3IPv6ZonePreserved(t *testing.T) {
	for _, srv := range []string{"fe80::1%eth0", "[fe80::1%eth0]:443"} {
		if got := stripBrackets(srv); got != "fe80::1%eth0" {
			t.Errorf("stripBrackets(%q)=%q，want fe80::1%%eth0", srv, got)
		}
		p := model.Normalize(map[string]any{
			"name": "V6-ZONE", "type": "trojan", "server": srv, "port": 443, "password": "pw",
		})
		for _, target := range []string{"mihomo", "sing-box", "URI"} {
			out, err := Produce([]model.Proxy{p}, target, Options{DeleteUnderscoreFields: true})
			if err != nil {
				t.Fatalf("[%s %s] Produce 失败: %v", srv, target, err)
			}
			// URI 是 URL：RFC 6874 要求 zone 的 % 写成 %25，否则 url.Parse 拒绝整条链接。
			// YAML/JSON 产物不是 URL，zone 保持原值。
			want := "fe80::1%eth0"
			if target == "URI" {
				want = "fe80::1%25eth0"
				if _, perr := url.Parse(strings.TrimSpace(string(out))); perr != nil {
					t.Errorf("[%s URI] 应为合法 URL: %v（%s）", srv, perr, out)
				}
			}
			if !strings.Contains(string(out), want) {
				t.Errorf("[%s %s] 应输出 %q: %s", srv, target, want, out)
			}
		}
	}
}

func TestR3MihomoJSONDeepUnderscoreAndTypes(t *testing.T) {
	p := model.Normalize(map[string]any{
		"name": "DEEP", "type": "ss", "server": "1.2.3.4", "port": 443,
		"cipher": "aes-128-gcm", "password": "pw",
		"extra":   map[string][]string{"_drop": {"x"}, "keep": {"a", "b"}},
		"deep":    []any{map[string]any{"_deep": "gone", "keep": "v"}},
		"ws-opts": map[string]any{"path": "/ws", "headers": map[string]string{"Host": "h.example.com", "_x": "gone"}},
	})
	for _, target := range []string{"mihomo", "JSON"} {
		out, err := Produce([]model.Proxy{p}, target, Options{DeleteUnderscoreFields: true})
		if err != nil {
			t.Fatalf("[%s] Produce 失败: %v", target, err)
		}
		body := string(out)
		for _, bad := range []string{"_drop", "_deep", "_x", "_x"} {
			if strings.Contains(body, bad) {
				t.Errorf("[%s] 递归剥 _ 失败，含 %q: %s", target, bad, body)
			}
		}
		for _, keep := range []string{"keep", "h.example.com", "Host", "a", "b", "v"} {
			if !strings.Contains(body, keep) {
				t.Errorf("[%s] 正常值被误删 %q: %s", target, keep, body)
			}
		}
	}
	// map[string][]string 归一为 map[string]any
	got := normalizeValueAndStripUnderscore(map[string][]string{"_drop": {"x"}, "keep": {"a"}})
	m, ok := got.(map[string]any)
	if !ok {
		t.Fatalf("map[string][]string 应归一 map[string]any，got %T", got)
	}
	if _, bad := m["_drop"]; bad {
		t.Error("_drop 应被剥")
	}
}
