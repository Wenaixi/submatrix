package producer

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/converter/model"
)

func decodeB64(s string) ([]byte, error) {
	return base64.StdEncoding.DecodeString(s)
}

// TestRealityOptsPresenceSkipsLineAndSingBox 锁定 REALITY 空判定：
// reality-opts 存在但 public-key 缺失/空/非 string 时，hasReality 必须为真，
// 行式格式整条跳过、sing-box 整条跳过，不得降级成普通 TLS 行或无 public_key 的 reality 对象。
func TestRealityOptsPresenceSkipsLineAndSingBox(t *testing.T) {
	cases := []struct {
		name string
		ro   any
	}{
		{"缺public-key仅sid", map[string]any{"short-id": "sid1"}},
		{"public-key空串", map[string]any{"public-key": "", "short-id": "sid1"}},
		{"public-key非string", map[string]any{"public-key": 12345, "short-id": "sid1"}},
		{"reality-opts空map", map[string]any{}},
	}
	for _, c := range cases {
		p := model.Normalize(map[string]any{
			"name": "BADREALITY", "type": "vless", "server": "1.2.3.4", "port": 443,
			"uuid": "11111111-2222-3333-4444-555555555555", "tls": true,
			"reality-opts": c.ro,
		})
		if !hasReality(p) {
			t.Fatalf("[%s] hasReality 应为 true（reality-opts 存在即 REALITY）", c.name)
		}
		for _, target := range []string{"surge", "loon", "qx", "egern", "sing-box"} {
			out, err := Produce([]model.Proxy{p}, target, Options{})
			if err != nil {
				t.Fatalf("[%s %s] Produce 失败: %v", c.name, target, err)
			}
			if strings.Contains(string(out), "BADREALITY") || strings.Contains(string(out), `"enabled": true`) && strings.Contains(string(out), "reality") {
				t.Errorf("[%s %s] 缺真实 public-key 的 REALITY 节点应整条跳过，不得降级输出: %s", c.name, target, out)
			}
			if strings.Contains(string(out), "BADREALITY") {
				t.Errorf("[%s %s] 缺真实 public-key 的 REALITY 节点应整条跳过: %s", c.name, target, out)
			}
		}
	}
	// 对照：有真实 public-key 时行式跳过、sing-box 保留。
	p := model.Normalize(map[string]any{
		"name": "GOODREALITY", "type": "vless", "server": "1.2.3.4", "port": 443,
		"uuid": "11111111-2222-3333-4444-555555555555", "tls": true,
		"reality-opts": map[string]any{"public-key": "PBKOK", "short-id": "sid1"},
	})
	if !hasReality(p) {
		t.Fatal("有 public-key 时 hasReality 应为 true")
	}
	out, _ := Produce([]model.Proxy{p}, "sing-box", Options{})
	if !strings.Contains(string(out), "PBKOK") {
		t.Errorf("有真实 public-key 的 REALITY 节点 sing-box 应保留: %s", out)
	}
	// map[string]string 形态的 reality-opts：真实 pbk 必须被读出，好节点不得因形态被误跳。
	pStr := model.Normalize(map[string]any{
		"name": "GOODREALITY-STR", "type": "vless", "server": "1.2.3.4", "port": 443,
		"uuid": "11111111-2222-3333-4444-555555555555", "tls": true,
		"reality-opts": map[string]string{"public-key": "PBKSTR", "short-id": "sid1"},
	})
	if realityPublicKey(pStr) != "PBKSTR" {
		t.Fatalf("map[string]string reality-opts 应读出 public-key，得到 %q", realityPublicKey(pStr))
	}
	out, _ = Produce([]model.Proxy{pStr}, "sing-box", Options{})
	if !strings.Contains(string(out), "PBKSTR") {
		t.Errorf("map[string]string 且有真实 pbk 的节点 sing-box 应输出 public_key=PBKSTR，不得丢 key 降级普通 TLS: %s", out)
	}
	if !strings.Contains(string(out), "GOODREALITY-STR") {
		t.Errorf("map[string]string 且有真实 pbk 的节点 sing-box 应保留，不得误跳: %s", out)
	}
	// map[string]string 且 pbk 为空：仍整跳。
	pEmpty := model.Normalize(map[string]any{
		"name": "BADREALITY-STR", "type": "vless", "server": "1.2.3.4", "port": 443,
		"uuid": "11111111-2222-3333-4444-555555555555", "tls": true,
		"reality-opts": map[string]string{"public-key": "", "short-id": "sid1"},
	})
	out, _ = Produce([]model.Proxy{pEmpty}, "sing-box", Options{})
	if strings.Contains(string(out), "BADREALITY-STR") {
		t.Errorf("map[string]string 且 pbk 为空应整跳: %s", out)
	}
}

// TestSingBoxPluginSemicolonSkips 锁定分号注入：host/path 含 ; = 空白换行时整条跳过并计数，
// 不得拼出第二个插件子参数。
func TestSingBoxPluginSemicolonSkips(t *testing.T) {
	badHosts := []string{"a.com;tls", "a.com=evil", "a.com path", "a.com\ntls", "a.com\tpath"}
	for _, host := range badHosts {
		p := model.Normalize(map[string]any{
			"name": "SS-INJ", "type": "ss", "server": "1.2.3.4", "port": 8388,
			"cipher": "aes-128-gcm", "password": "pw", "plugin": "obfs",
			"plugin-opts": map[string]any{"mode": "http", "host": host},
		})
		out, err := Produce([]model.Proxy{p}, "sing-box", Options{})
		if err != nil {
			t.Fatalf("Produce 失败: %v", err)
		}
		if strings.Contains(string(out), "SS-INJ") {
			t.Errorf("host=%q 含结构字符应整条跳过，不得拼插件子参数: %s", host, out)
		}
	}
	badPath := model.Normalize(map[string]any{
		"name": "SS-INJ2", "type": "ss", "server": "1.2.3.4", "port": 8388,
		"cipher": "aes-128-gcm", "password": "pw", "plugin": "v2ray-plugin",
		"plugin-opts": map[string]any{"mode": "websocket", "host": "ok.example.com", "path": "/ws;tls"},
	})
	out, err := Produce([]model.Proxy{badPath}, "sing-box", Options{})
	if err != nil {
		t.Fatalf("Produce 失败: %v", err)
	}
	if strings.Contains(string(out), "SS-INJ2") {
		t.Errorf("path 含分号应整条跳过: %s", out)
	}
	// 对照：合法 host/path 照常输出。
	good := model.Normalize(map[string]any{
		"name": "SS-OK", "type": "ss", "server": "1.2.3.4", "port": 8388,
		"cipher": "aes-128-gcm", "password": "pw", "plugin": "obfs",
		"plugin-opts": map[string]any{"mode": "tls", "host": "cdn.example.com"},
	})
	out, _ = Produce([]model.Proxy{good}, "sing-box", Options{})
	if !strings.Contains(string(out), "cdn.example.com") {
		t.Errorf("合法 host 应照常输出: %s", out)
	}
}

// TestQXIPv6JoinHostPort 锁定 IPv6 括号：QX 行 host:port 必须用 JoinHostPort，
// IPv6 地址带 []，否则端口解析歧义。已带外层 [] 的输入不得叠成双括号。
func TestQXIPv6JoinHostPort(t *testing.T) {
	p := model.Normalize(map[string]any{
		"name": "V6NODE", "type": "trojan", "server": "2001:db8::1", "port": 443,
		"password": "pw",
	})
	out, err := Produce([]model.Proxy{p}, "qx", Options{})
	if err != nil {
		t.Fatalf("Produce 失败: %v", err)
	}
	body := string(out)
	if !strings.Contains(body, "[2001:db8::1]:443") {
		t.Errorf("QX IPv6 应为 [2001:db8::1]:443，得到: %s", body)
	}
	if strings.Contains(body, "trojan=2001:db8::1:443") {
		t.Errorf("QX IPv6 不得无括号直拼: %s", body)
	}
	// 已带括号输入：恰一层括号。
	p2 := model.Normalize(map[string]any{
		"name": "V6NODE2", "type": "trojan", "server": "[2001:db8::1]", "port": 443,
		"password": "pw",
	})
	out, err = Produce([]model.Proxy{p2}, "qx", Options{})
	if err != nil {
		t.Fatalf("Produce 失败: %v", err)
	}
	body = string(out)
	if strings.Count(body, "[2001:db8::1]:443") != 1 || strings.Contains(body, "[[") {
		t.Errorf("已带括号 IPv6 应恰一层括号：%s", body)
	}
}

// TestInvalidPortSkipped 锁定端口校验：0/负数/越界/非数字一律跳过并计数，不得落盘。
func TestInvalidPortSkipped(t *testing.T) {
	ports := []any{0, -1, 65536, 70000, "abc", "9999999999999999999", ""}
	for _, port := range ports {
		p := model.Normalize(map[string]any{
			"name": "BADPORT", "type": "trojan", "server": "1.2.3.4", "port": port,
			"password": "pw",
		})
		if p.ValidPort() {
			t.Errorf("port=%v (%T) 应判非法", port, port)
		}
		for _, target := range []string{"surge", "loon", "qx", "egern", "sing-box", "mihomo", "stash", "URI"} {
			out, err := Produce([]model.Proxy{p}, target, Options{})
			if err != nil {
				t.Fatalf("[port=%v %s] Produce 失败: %v", port, target, err)
			}
			if strings.Contains(string(out), "BADPORT") || strings.Contains(string(out), "1.2.3.4") {
				t.Errorf("[port=%v %s] 非法端口节点不得落盘: %s", port, target, out)
			}
		}
	}
	// 对照：合法端口（含边界）照常输出。
	for _, port := range []any{1, 443, 65535} {
		p := model.Normalize(map[string]any{
			"name": "OKPORT", "type": "trojan", "server": "1.2.3.4", "port": port,
			"password": "pw",
		})
		if !p.ValidPort() {
			t.Fatalf("port=%v 应判合法", port)
		}
		out, _ := Produce([]model.Proxy{p}, "qx", Options{})
		if !strings.Contains(string(out), "OKPORT") {
			t.Errorf("port=%v 合法节点应输出: %s", port, out)
		}
	}
}

// TestPluginOptsWrongTypeSkips 锁定 plugin-opts 异型跳过：
// 非 map 形态（字符串/数字/切片）断言失败时整条跳过，不得静默套默认 http/websocket 丢 host；
// map[string]string 常见形态必须正常识别。
func TestPluginOptsWrongTypeSkips(t *testing.T) {
	wrong := []any{"host=evil.com", 123, []string{"mode=tls"}}
	for _, wo := range wrong {
		p := model.Normalize(map[string]any{
			"name": "SS-WRONG", "type": "ss", "server": "1.2.3.4", "port": 8388,
			"cipher": "aes-128-gcm", "password": "pw", "plugin": "obfs",
			"plugin-opts": wo,
		})
		for _, target := range []string{"surge", "loon", "qx", "egern", "sing-box", "URI"} {
			out, err := Produce([]model.Proxy{p}, target, Options{})
			if err != nil {
				t.Fatalf("[%T %s] Produce 失败: %v", wo, target, err)
			}
			if strings.Contains(string(out), "SS-WRONG") {
				t.Errorf("[plugin-opts=%T %s] 异型 plugin-opts 应整条跳过，不得静默默认: %s", wo, target, out)
			}
		}
	}
	// map[string]string 形态必须能读出 mode/host。
	p := model.Normalize(map[string]any{
		"name": "SS-STRMAP", "type": "ss", "server": "1.2.3.4", "port": 8388,
		"cipher": "aes-128-gcm", "password": "pw", "plugin": "obfs",
		"plugin-opts": map[string]string{"mode": "tls", "host": "cdn.example.com"},
	})
	for _, target := range []string{"surge", "sing-box"} {
		out, err := Produce([]model.Proxy{p}, target, Options{})
		if err != nil {
			t.Fatalf("[strmap %s] Produce 失败: %v", target, err)
		}
		if strings.Contains(string(out), "SS-STRMAP") && !strings.Contains(string(out), "cdn.example.com") {
			t.Errorf("[strmap %s] map[string]string 的 host 应被读出: %s", target, out)
		}
		if !strings.Contains(string(out), "SS-STRMAP") {
			t.Errorf("[strmap %s] 合法 map[string]string 不得误跳: %s", target, out)
		}
	}
	// 值级异型同口径：host/mode/path 存在但非 string（含 nil）必须整跳，
	// 不得取空串后套默认 http/websocket。覆盖 parseSSObfs/singbox/uri 共用判定。
	valueWrong := []map[string]any{
		{"mode": "tls", "host": 12345},
		{"mode": 999, "host": "cdn.example.com"},
		{"mode": "tls", "host": nil},
	}
	for _, wo := range valueWrong {
		p := model.Normalize(map[string]any{
			"name": "SS-VALWRONG", "type": "ss", "server": "1.2.3.4", "port": 8388,
			"cipher": "aes-128-gcm", "password": "pw", "plugin": "obfs",
			"plugin-opts": wo,
		})
		for _, target := range []string{"surge", "sing-box", "URI"} {
			out, err := Produce([]model.Proxy{p}, target, Options{})
			if err != nil {
				t.Fatalf("[%v %s] Produce 失败: %v", wo, target, err)
			}
			if strings.Contains(string(out), "SS-VALWRONG") {
				t.Errorf("[plugin-opts=%v %s] 关键值非 string 应整跳，不得默认套参: %s", wo, target, out)
			}
		}
	}
	// path 按分支收窄：obfs 分支不查未用的 path 键（异型 path 不误杀），
	// v2ray-plugin 分支查 path（合法 websocket mode 下 path 异型整跳，不用非法 mode 掩盖）。
	obfsBadPath := model.Normalize(map[string]any{
		"name": "SS-OBFS-BADPATH", "type": "ss", "server": "1.2.3.4", "port": 8388,
		"cipher": "aes-128-gcm", "password": "pw", "plugin": "obfs",
		"plugin-opts": map[string]any{"mode": "tls", "host": "cdn.example.com", "path": 42},
	})
	for _, target := range []string{"surge", "sing-box", "URI"} {
		out, err := Produce([]model.Proxy{obfsBadPath}, target, Options{})
		if err != nil {
			t.Fatalf("[obfs异型path %s] Produce 失败: %v", target, err)
		}
		if !strings.Contains(string(out), "SS-OBFS-BADPATH") {
			t.Errorf("[obfs异型path %s] obfs 分支未用 path 不得误杀合法节点: %s", target, out)
		}
	}
	v2BadPath := model.Normalize(map[string]any{
		"name": "SS-V2-BADPATH", "type": "ss", "server": "1.2.3.4", "port": 8388,
		"cipher": "aes-128-gcm", "password": "pw", "plugin": "v2ray-plugin",
		"plugin-opts": map[string]any{"mode": "websocket", "host": "cdn.example.com", "path": 42},
	})
	for _, target := range []string{"sing-box", "URI"} {
		out, err := Produce([]model.Proxy{v2BadPath}, target, Options{})
		if err != nil {
			t.Fatalf("[v2ray异型path %s] Produce 失败: %v", target, err)
		}
		if strings.Contains(string(out), "SS-V2-BADPATH") {
			t.Errorf("[v2ray异型path %s] 合法 mode 下 path 异型应整跳: %s", target, out)
		}
	}
}

// TestURIReworkDirect 锁定 uri 目标直测：分号注入、plugin-opts 异型、非法端口、IPv6 均不得进入 URI，
// 且合法节点（含 IPv6）的 [ipv6]:port 形态正确。不依赖“委托结构”推断。
func TestURIReworkDirect(t *testing.T) {
	// 分号注入：host 含 ; 时整条跳过，不得拼出第二个插件子参数。
	inj := model.Normalize(map[string]any{
		"name": "URI-INJ", "type": "ss", "server": "1.2.3.4", "port": 8388,
		"cipher": "aes-128-gcm", "password": "pw", "plugin": "obfs",
		"plugin-opts": map[string]any{"mode": "http", "host": "a.com;tls"},
	})
	out, err := Produce([]model.Proxy{inj}, "URI", Options{})
	if err != nil {
		t.Fatalf("URI Produce 失败: %v", err)
	}
	if strings.Contains(string(out), "URI-INJ") || strings.Contains(string(out), "obfs-host=a.com") {
		t.Errorf("URI host 分号注入应整跳: %s", out)
	}
	// 异型（类型级）：plugin-opts 非 map 整跳。
	wrong := model.Normalize(map[string]any{
		"name": "URI-WRONG", "type": "ss", "server": "1.2.3.4", "port": 8388,
		"cipher": "aes-128-gcm", "password": "pw", "plugin": "obfs",
		"plugin-opts": "host=evil.com",
	})
	out, _ = Produce([]model.Proxy{wrong}, "URI", Options{})
	if strings.Contains(string(out), "URI-WRONG") {
		t.Errorf("URI plugin-opts 类型异型应整跳: %s", out)
	}
	// 非法端口：0 端口整跳。
	badPort := model.Normalize(map[string]any{
		"name": "URI-BADPORT", "type": "trojan", "server": "1.2.3.4", "port": 0,
		"password": "pw",
	})
	out, _ = Produce([]model.Proxy{badPort}, "URI", Options{})
	if strings.Contains(string(out), "URI-BADPORT") || strings.Contains(string(out), "1.2.3.4") {
		t.Errorf("URI port=0 应整跳: %s", out)
	}
	// IPv6 正向：trojan/vless/ss 均为 [ipv6]:port，且已带括号输入不双括号。
	for _, tc := range []struct {
		typ      string
		extra    map[string]any
		wantPfx  string
	}{
		{"trojan", map[string]any{"password": "pw"}, "trojan://"},
		{"vless", map[string]any{"uuid": "11111111-2222-3333-4444-555555555555"}, "vless://"},
		{"ss", map[string]any{"cipher": "aes-128-gcm", "password": "pw"}, "ss://"},
		{"hysteria2", map[string]any{"password": "pw"}, "hysteria2://"},
		{"tuic", map[string]any{"uuid": "11111111-2222-3333-4444-555555555555", "password": "pw"}, "tuic://"},
	} {
		raw := map[string]any{"name": "URI-V6", "type": tc.typ, "server": "2001:db8::1", "port": 443}
		for k, v := range tc.extra {
			raw[k] = v
		}
		p := model.Normalize(raw)
		out, err := Produce([]model.Proxy{p}, "URI", Options{})
		if err != nil {
			t.Fatalf("[%s] URI Produce 失败: %v", tc.typ, err)
		}
		body := string(out)
		if !strings.HasPrefix(body, tc.wantPfx) || !strings.Contains(body, "@[2001:db8::1]:443") {
			t.Errorf("[%s] URI IPv6 应为 @[2001:db8::1]:443，得到: %s", tc.typ, body)
		}
		if strings.Contains(body, "@2001:db8::1:443") {
			t.Errorf("[%s] URI IPv6 不得无括号: %s", tc.typ, body)
		}
		// 已带括号输入：恰一层。
		raw["server"] = "[2001:db8::1]"
		p2 := model.Normalize(raw)
		out, _ = Produce([]model.Proxy{p2}, "URI", Options{})
		body = string(out)
		if strings.Count(body, "@[2001:db8::1]:443") != 1 || strings.Contains(body, "[[") {
			t.Errorf("[%s] URI 已带括号 IPv6 应恰一层括号: %s", tc.typ, body)
		}
	}
	// URI 空 pbk 整跳：删 vlessToURI 空 pbk 守卫须红，不得降级成 security=tls 行。
	emptyPBK := model.Normalize(map[string]any{
		"name": "URI-EMPTYPBK", "type": "vless", "server": "1.2.3.4", "port": 443,
		"uuid": "11111111-2222-3333-4444-555555555555", "tls": true,
		"reality-opts": map[string]any{"public-key": "", "short-id": "sid1"},
	})
	out, _ = Produce([]model.Proxy{emptyPBK}, "URI", Options{})
	if strings.Contains(string(out), "URI-EMPTYPBK") || strings.Contains(string(out), "1.2.3.4") {
		t.Errorf("URI 空 pbk 应整跳，不得降级输出: %s", out)
	}
}

// TestAddressNormalizationRework 锁定第二路复验：地址归一（循环剥括号/带端口拆分）、
// 空 server 六目标整跳、分字段 [IPv6] 归一（surge/loon/singbox/vmess add 不带括号）。
func TestAddressNormalizationRework(t *testing.T) {
	// stripBrackets 单元口径（含裸 IPv6 不误剥）。
	cases := map[string]string{
		"[[2001:db8::1]]":  "2001:db8::1",
		"[2001:db8::1]":    "2001:db8::1",
		"[::1]:443":        "::1",
		"example.com:443":  "example.com",
		"2001:db8::1":      "2001:db8::1",
		"::1":              "::1",
		"example.com":      "example.com",
		"":                 "",
		"[[::1]]:443":      "::1",
		// 残余返工：非数字端口/未闭合/尾随垃圾归一成 ""（触发整跳），裸 IPv6 保留。
		"[::1]:abc":        "",
		"example.com:abc":  "",
		"[::1]extra":       "",
		"[[::1]]:abc":      "",
		"[::1":             "",
		"::1]":             "",
	}
	for in, want := range cases {
		if got := stripBrackets(in); got != want {
			t.Errorf("stripBrackets(%q) = %q, want %q", in, got, want)
		}
	}
	// 端到端：双括号与带端口输入不双括号、端口不串行。
	for _, srv := range []string{"[[2001:db8::1]]", "[2001:db8::1]:443", "example.com:443"} {
		p := model.Normalize(map[string]any{
			"name": "ADDR-NORM", "type": "trojan", "server": srv, "port": 443, "password": "pw",
		})
		out, err := Produce([]model.Proxy{p}, "qx", Options{})
		if err != nil {
			t.Fatalf("[%s] Produce 失败: %v", srv, err)
		}
		body := string(out)
		if strings.Contains(body, "[[") || strings.Contains(body, "]]:") {
			t.Errorf("[%s] QX 不得双括号: %s", srv, body)
		}
		if strings.Contains(srv, "example.com") && !strings.Contains(body, "example.com:443") {
			t.Errorf("[%s] QX 域名带端口输入应归一为 example.com:443（不串端口）: %s", srv, body)
		}
	}
	// 空 server 六目标（surge/loon/qx/egern/sing-box/URI）整跳，禁止 :443 非法行。
	for _, target := range []string{"surge", "loon", "qx", "egern", "sing-box", "URI"} {
		p := model.Normalize(map[string]any{
			"name": "EMPTY-SERVER", "type": "trojan", "server": "", "port": 443, "password": "pw",
		})
		out, err := Produce([]model.Proxy{p}, target, Options{})
		if err != nil {
			t.Fatalf("[空server %s] Produce 失败: %v", target, err)
		}
		body := string(out)
		if strings.Contains(body, "EMPTY-SERVER") || strings.Contains(body, ":443") {
			t.Errorf("[空server %s] 空 server 应整跳，禁止产出 :443 非法行: %s", target, body)
		}
	}
	// 坏地址形态六目标整跳：非数字端口/尾随垃圾不得被 Join 包成非法行，裸 IPv6 正常保留。
	for _, srv := range []string{"[::1]:abc", "example.com:abc", "[::1]extra", "[[::1]]:abc"} {
		for _, target := range []string{"surge", "loon", "qx", "egern", "sing-box", "URI"} {
			p := model.Normalize(map[string]any{
				"name": "BAD-ADDR", "type": "trojan", "server": srv, "port": 443, "password": "pw",
			})
			out, err := Produce([]model.Proxy{p}, target, Options{})
			if err != nil {
				t.Fatalf("[坏地址%s %s] Produce 失败: %v", srv, target, err)
			}
			body := string(out)
			if strings.Contains(body, "BAD-ADDR") || strings.Contains(body, srv) {
				t.Errorf("[坏地址%s %s] 应整跳，不得产出非法行: %s", srv, target, body)
			}
		}
	}
	for _, srv := range []string{"2001:db8::1", "::1"} {
		p := model.Normalize(map[string]any{
			"name": "BARE-V6", "type": "trojan", "server": srv, "port": 443, "password": "pw",
		})
		out, _ := Produce([]model.Proxy{p}, "qx", Options{})
		if !strings.Contains(string(out), "BARE-V6") {
			t.Errorf("[裸IPv6 %s] 合法裸 IPv6 应正常保留，不得误跳: %s", srv, out)
		}
	}
	// 分字段归一：[IPv6] 输入不得原样进 host 字段。
	// surge/loon 的 server 字段：裸 host 无括号。
	for _, target := range []string{"surge", "loon"} {
		p := model.Normalize(map[string]any{
			"name": "FIELD-V6", "type": "trojan", "server": "[2001:db8::1]", "port": 443, "password": "pw",
		})
		out, _ := Produce([]model.Proxy{p}, target, Options{})
		body := string(out)
		if strings.Contains(body, "[2001:db8::1]") && target == "surge" {
			// surge server 是独立字段（逗号分段），不得带括号原样进。
			t.Errorf("[%s] server 字段应归一裸 host，不得原样带括号: %s", target, body)
		}
		if target == "loon" && strings.Contains(body, "[2001:db8::1]") {
			t.Errorf("[%s] server 字段应归一裸 host，不得原样带括号: %s", target, body)
		}
		if !strings.Contains(body, "2001:db8::1") {
			t.Errorf("[%s] 应含归一后裸 IPv6: %s", target, body)
		}
	}
	// singbox Server()：裸 host 无括号（server_port 独立字段）。
	p := model.Normalize(map[string]any{
		"name": "SB-V6", "type": "trojan", "server": "[2001:db8::1]", "port": 443, "password": "pw",
	})
	out, _ := Produce([]model.Proxy{p}, "sing-box", Options{})
	if strings.Contains(string(out), "[2001:db8::1]") || !strings.Contains(string(out), `"2001:db8::1"`) {
		t.Errorf("sing-box server 应归一裸 IPv6: %s", out)
	}
	// vmess URI add：归一裸 IPv6（解码 base64 JSON 后断言，删归一须红）。
	pv := model.Normalize(map[string]any{
		"name": "VM-V6", "type": "vmess", "server": "[2001:db8::1]", "port": 443,
		"uuid": "11111111-2222-3333-4444-555555555555",
	})
	out, _ = Produce([]model.Proxy{pv}, "URI", Options{})
	body := decodeFirstURI(t, string(out))
	if !strings.Contains(body, `"add":"2001:db8::1"`) || strings.Contains(body, "[2001:db8::1]") {
		t.Errorf("vmess URI add 应归一裸 IPv6: %s", body)
	}
}

// decodeFirstURI 取 URI 输出首行并 base64 解码 vmess 的 JSON 载荷（仅供断言 add 字段）。
func decodeFirstURI(t *testing.T, s string) string {
	t.Helper()
	// vmess://<base64>，取第一行。
	line := strings.TrimSpace(strings.SplitN(s, "\n", 2)[0])
	enc := strings.TrimPrefix(line, "vmess://")
	// 补齐 padding 后解码。
	for len(enc)%4 != 0 {
		enc += "="
	}
	b, err := decodeB64(enc)
	if err != nil {
		t.Fatalf("解码 vmess URI 失败: %v（原始: %s）", err, s)
	}
	return string(b)
}

// TestVMessURIJSONEscaping 锁定 vmess URI 的 JSON 载荷必须由 json.Marshal 生成。
// 手写 %q 对控制字符输出 \x01（JSON 非法），上游订阅源可用 YAML 双引号
// 把控制字符塞进节点名，客户端收到后整条 URI 解析失败。
func TestVMessURIJSONEscaping(t *testing.T) {
	p := model.Normalize(map[string]any{
		"name": "bad\x01name", "type": "vmess", "server": "1.2.3.4", "port": 443,
		"uuid": "11111111-2222-3333-4444-555555555555",
	})
	out, err := Produce([]model.Proxy{p}, "URI", Options{})
	if err != nil {
		t.Fatalf("Produce 失败: %v", err)
	}
	body := decodeFirstURI(t, string(out))
	var obj map[string]any
	if err := json.Unmarshal([]byte(body), &obj); err != nil {
		t.Fatalf("vmess URI 载荷不是合法 JSON: %v（原文 %q）", err, body)
	}
	if obj["ps"] != "bad\x01name" {
		t.Errorf("ps 应保留原始节点名，实际 %v", obj["ps"])
	}
}
