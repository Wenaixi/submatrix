package producer

import (
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/converter/model"
)

// 本文件锁定 2026-12-12 评审确认的 live 产物缺陷（全部在 multiFormatTargets 的活路径上）：
//   - ver2-new-01 REALITY 节点被降级成普通 TLS 行
//   - ver2-new-02 QX vmess 同一行两个 obfs= / loon+qx 的 vless 缺 ws
//   - ver2-new-03 ss 的 plugin/plugin-opts 被整段丢弃
//   - save-converter-08 hysteria2 的 salamander 混淆被丢弃（客户端无对应字段）
//   - save-converter-09 loon/qx SSR 的 protocol/obfs 未转义
// 表驱动，每条断言在修复前都应失败。

func realityNode() model.Proxy {
	return model.Normalize(map[string]any{
		"name": "REALITY-01", "type": "vless", "server": "1.2.3.4", "port": 443,
		"uuid": "11111111-2222-3333-4444-555555555555", "tls": true,
		"servername": "www.example.com", "client-fingerprint": "chrome",
		"reality-opts": map[string]any{"public-key": "PBK", "short-id": "sid1"},
	})
}

// TestRealitySkippedInLineFormats：行式格式没有 REALITY 表示法时，
// 该节点必须整条跳过，而不是写成一条普通 vless+tls 行；Egern 有 reality
// 字段，必须保留。
func TestRealitySkippedInLineFormats(t *testing.T) {
	for _, target := range []string{"surge", "loon", "qx"} {
		out, err := Produce([]model.Proxy{realityNode()}, target, Options{})
		if err != nil {
			t.Fatalf("[%s] Produce 失败: %v", target, err)
		}
		if strings.Contains(string(out), "REALITY-01") {
			t.Errorf("[%s] REALITY 节点被写成普通 TLS 行（客户端按普通握手必被服务端拒绝）：%s", target, out)
		}
	}

	// 对照：Egern 有 reality 字段，必须保留节点并带上 public_key。
	egernOut, egernErr := Produce([]model.Proxy{realityNode()}, "egern", Options{})
	if egernErr != nil {
		t.Fatalf("egern Produce 失败: %v", egernErr)
	}
	if !strings.Contains(string(egernOut), "REALITY-01") || !strings.Contains(string(egernOut), "public_key: PBK") {
		t.Errorf("egern 应保留 REALITY 节点并输出 reality.public_key：%s", egernOut)
	}

	// 对照：sing-box 能如实表达 reality，必须保留节点并带上 public_key。
	out, err := Produce([]model.Proxy{realityNode()}, "sing-box", Options{})
	if err != nil {
		t.Fatalf("sing-box Produce 失败: %v", err)
	}
	if !strings.Contains(string(out), "\"reality\"") || !strings.Contains(string(out), "PBK") {
		t.Errorf("sing-box 应保留 reality 对象与 public_key：%s", out)
	}
}

// TestQXObfsSingleValue：QX 的 vmess/vless 一行只能有一个 obfs= 键，
// ws 节点按是否 TLS 取 wss/ws，且必须带 obfs-uri / obfs-host。
func TestQXObfsSingleValue(t *testing.T) {
	cases := []struct {
		typ      string
		tls      bool
		wantObfs string
	}{
		{"vmess", true, "wss"},
		{"vmess", false, "ws"},
		{"vless", true, "wss"},
		{"vless", false, "ws"},
	}
	for _, c := range cases {
		p := model.Normalize(map[string]any{
			"name": "WS-NODE", "type": c.typ, "server": "5.6.7.8", "port": 443,
			"uuid": "11111111-2222-3333-4444-555555555555",
			"tls":  c.tls, "sni": "a.example.com", "network": "ws",
			"ws-opts": map[string]any{
				"path": "/ws", "headers": map[string]any{"Host": "h.example.com"},
			},
		})
		out, err := Produce([]model.Proxy{p}, "qx", Options{})
		if err != nil {
			t.Fatalf("[%s tls=%v] Produce 失败: %v", c.typ, c.tls, err)
		}
		body := strings.TrimSpace(string(out))
		if n := strings.Count(body, "obfs="); n != 1 {
			t.Errorf("[%s tls=%v] QX 行出现 %d 个 obfs=，同一行只允许一个：%s", c.typ, c.tls, n, body)
		}
		if !strings.Contains(body, "obfs="+c.wantObfs) {
			t.Errorf("[%s tls=%v] 期望 obfs=%s：%s", c.typ, c.tls, c.wantObfs, body)
		}
		if !strings.Contains(body, "obfs-uri=/ws") || !strings.Contains(body, "obfs-host=h.example.com") {
			t.Errorf("[%s tls=%v] ws 节点缺 obfs-uri / obfs-host：%s", c.typ, c.tls, body)
		}
	}
}

// TestLoonVLESSKeepsWS：Loon 的 vless 分支此前完全没有 ws 处理，
// vless+ws 节点被降级成裸 TCP。
func TestLoonVLESSKeepsWS(t *testing.T) {
	p := model.Normalize(map[string]any{
		"name": "VLESS-WS", "type": "vless", "server": "5.6.7.8", "port": 443,
		"uuid": "11111111-2222-3333-4444-555555555555", "network": "ws",
		"ws-opts": map[string]any{
			"path": "/ws", "headers": map[string]any{"Host": "h.example.com"},
		},
	})
	out, err := Produce([]model.Proxy{p}, "loon", Options{})
	if err != nil {
		t.Fatalf("Produce 失败: %v", err)
	}
	body := string(out)
	if !strings.Contains(body, "transport=ws") {
		t.Errorf("Loon 的 vless 缺 transport=ws：%s", body)
	}
	if !strings.Contains(body, "path=/ws") || !strings.Contains(body, "host=h.example.com") {
		t.Errorf("Loon 的 vless 缺 path / host：%s", body)
	}
}

// TestSSSimpleObfsKeepsParams：ss 的 simple-obfs 必须在行式产物里带 obfs/obfs-host，
// 否则客户端按无混淆握手，服务端期望混淆，节点必然连不上。
func TestSSSimpleObfsKeepsParams(t *testing.T) {
	p := model.Normalize(map[string]any{
		"name": "SS-OBFS", "type": "ss", "server": "1.2.3.4", "port": 8388,
		"cipher": "aes-128-gcm", "password": "pw",
		"plugin":      "obfs",
		"plugin-opts": map[string]any{"mode": "tls", "host": "cdn.example.com"},
	})
	// Egern 是 YAML 对象格式，obfs 字段由 egern_test.go 的
	// TestEgernSSObfsFields 覆盖，这里只验行式格式。
	for _, target := range []string{"surge", "loon", "qx"} {
		out, err := Produce([]model.Proxy{p}, target, Options{})
		if err != nil {
			t.Fatalf("[%s] Produce 失败: %v", target, err)
		}
		body := string(out)
		if n := strings.Count(body, "obfs="); n != 1 {
			t.Errorf("[%s] 期望恰好一个 obfs=，实际 %d：%s", target, n, body)
		}
		if !strings.Contains(body, "obfs=tls") {
			t.Errorf("[%s] 缺 obfs=tls：%s", target, body)
		}
		if !strings.Contains(body, "obfs-host=cdn.example.com") {
			t.Errorf("[%s] 缺 obfs-host：%s", target, body)
		}
	}
}

// TestSSV2RayPluginSkipped：v2ray-plugin 在四种行式格式里没有等价字段，
// 必须整条跳过，不能写出客户端不认的键。
func TestSSV2RayPluginSkipped(t *testing.T) {
	p := model.Normalize(map[string]any{
		"name": "SS-V2RAY", "type": "ss", "server": "1.2.3.4", "port": 8388,
		"cipher": "aes-128-gcm", "password": "pw",
		"plugin":      "v2ray-plugin",
		"plugin-opts": map[string]any{"mode": "websocket", "host": "cdn.example.com", "path": "/ws"},
	})
	for _, target := range []string{"surge", "loon", "qx", "egern"} {
		out, err := Produce([]model.Proxy{p}, target, Options{})
		if err != nil {
			t.Fatalf("[%s] Produce 失败: %v", target, err)
		}
		if strings.Contains(string(out), "SS-V2RAY") {
			t.Errorf("[%s] v2ray-plugin 无对应字段，应跳过节点：%s", target, out)
		}
	}
}

// TestHysteria2ObfsSkippedInLineFormats：行式格式没有 hysteria2 的
// salamander 混淆字段，硬塞 obfs= 会造非法行，因此整条跳过；Egern 有
// obfs/obfs_password，必须保留；
// 无混淆的 hysteria2 必须照常输出（防误伤）。
func TestHysteria2ObfsSkippedInLineFormats(t *testing.T) {
	obfsNode := model.Normalize(map[string]any{
		"name": "HY2-OBFS", "type": "hysteria2", "server": "1.2.3.4", "port": 443,
		"password": "pw", "obfs": "salamander", "obfs-password": "pw2",
	})
	for _, target := range []string{"surge", "loon", "qx"} {
		out, err := Produce([]model.Proxy{obfsNode}, target, Options{})
		if err != nil {
			t.Fatalf("[%s] Produce 失败: %v", target, err)
		}
		if strings.Contains(string(out), "HY2-OBFS") {
			t.Errorf("[%s] 带混淆的 hysteria2 被写成无混淆行（必然握手失败）：%s", target, out)
		}
	}

	egernOut, egernErr := Produce([]model.Proxy{obfsNode}, "egern", Options{})
	if egernErr != nil {
		t.Fatalf("egern Produce 失败: %v", egernErr)
	}
	if !strings.Contains(string(egernOut), "HY2-OBFS") || !strings.Contains(string(egernOut), "obfs_password") {
		t.Errorf("egern 支持 salamander，应保留节点并输出 obfs_password：%s", egernOut)
	}

	// 无混淆的 hysteria2 不能被误伤
	plain := model.Normalize(map[string]any{
		"name": "HY2-PLAIN", "type": "hysteria2", "server": "1.2.3.4", "port": 443, "password": "pw",
	})
	out, err := Produce([]model.Proxy{plain}, "surge", Options{})
	if err != nil {
		t.Fatalf("Produce 失败: %v", err)
	}
	if !strings.Contains(string(out), "HY2-PLAIN") {
		t.Errorf("无混淆的 hysteria2 被误删：%s", out)
	}

	// sing-box 能表达混淆，必须保留
	sb, err := Produce([]model.Proxy{obfsNode}, "sing-box", Options{})
	if err != nil {
		t.Fatalf("sing-box Produce 失败: %v", err)
	}
	if !strings.Contains(string(sb), "salamander") {
		t.Errorf("sing-box 应保留 obfs 对象：%s", sb)
	}
}

// TestSSRLineInjectionSanitized：loon/qx 的 SSR protocol/obfs 来自外部订阅源，
// 含换行会凭空多出一条代理行，含逗号会注入额外参数。
func TestSSRLineInjectionSanitized(t *testing.T) {
	p := model.Normalize(map[string]any{
		"name": "SSR-01", "type": "ssr", "server": "1.2.3.4", "port": 8388,
		"cipher": "aes-256-cfb", "password": "pw",
		"protocol": "origin\nss://pwned@evil:1#x",
		"obfs":     "http, injected=true",
	})
	for _, target := range []string{"loon", "qx"} {
		out, err := Produce([]model.Proxy{p}, target, Options{})
		if err != nil {
			t.Fatalf("[%s] Produce 失败: %v", target, err)
		}
		body := string(out)
		lines := strings.Split(strings.TrimSpace(body), "\n")
		if len(lines) != 1 {
			t.Errorf("[%s] protocol/obfs 里的换行注入了伪造代理行（%d 行）：%q", target, len(lines), body)
		}
		if strings.Contains(body, ", injected=true") || strings.Contains(body, ",injected=true") {
			t.Errorf("[%s] protocol/obfs 里的逗号注入了额外参数：%s", target, body)
		}
		for _, line := range lines {
			if strings.HasPrefix(strings.TrimSpace(line), "ss://pwned") {
				t.Errorf("[%s] 注入了伪造代理行：%q", target, line)
			}
		}
	}
}
