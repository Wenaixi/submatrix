package producer

// 本文件锁定 sing-box 的四个能力补齐（FIX-04，2026-12-04）。
//
// 核心缺陷：buildSingBoxTLS 原先一律要求 `tls: true`，而 hysteria2 / tuic /
// anytls 三种协议**本身强制 TLS**，解析层不写 `tls` 字段。结果这三种协议
// 转成 sing-box 后完全没有 tls 对象，客户端会拒绝连接。

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/converter/model"
)

func singboxOutbound(t *testing.T, raw map[string]any) map[string]any {
	t.Helper()
	out, err := Produce([]model.Proxy{model.Normalize(raw)}, "singbox", Options{})
	if err != nil {
		t.Fatalf("Produce 失败: %v", err)
	}
	var doc struct {
		Outbounds []map[string]any `json:"outbounds"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatalf("输出不是合法 JSON: %v", err)
	}
	if len(doc.Outbounds) != 1 {
		t.Fatalf("应产出 1 个 outbound，实际 %d（输出 %s）", len(doc.Outbounds), out)
	}
	return doc.Outbounds[0]
}

// TestSingBoxImpliedTLSProtocols 是核心回归：三个隐式 TLS 协议都必须带 tls 对象。
func TestSingBoxImpliedTLSProtocols(t *testing.T) {
	cases := []map[string]any{
		{"type": "hysteria2", "server": "1.2.3.4", "port": 443, "password": "pw", "sni": "a.com"},
		{"type": "tuic", "server": "1.2.3.4", "port": 443, "uuid": "u", "password": "pw"},
		{"type": "anytls", "server": "1.2.3.4", "port": 443, "password": "pw"},
	}
	for _, raw := range cases {
		ob := singboxOutbound(t, raw)
		tls, ok := ob["tls"].(map[string]any)
		if !ok {
			t.Errorf("%s 缺少 tls 对象（节点数据里没有 tls:true，协议本身强制 TLS）", raw["type"])
			continue
		}
		if tls["enabled"] != true {
			t.Errorf("%s 的 tls.enabled 应为 true，实际 %v", raw["type"], tls["enabled"])
		}
	}
}

// TestSingBoxPlainProtocolStillRespectsTLSFlag 确认修复没有把「非 TLS 协议」也强行加 TLS。
func TestSingBoxPlainProtocolStillRespectsTLSFlag(t *testing.T) {
	ob := singboxOutbound(t, map[string]any{
		"type": "trojan", "server": "1.2.3.4", "port": 443, "password": "pw",
	})
	if _, ok := ob["tls"]; ok {
		t.Error("trojan 未标 tls:true 时不该凭空加 tls 对象")
	}
}

// TestSingBoxHysteria2Obfs 锁定 obfs 的字段重排（平铺 → 嵌套对象）。
func TestSingBoxHysteria2Obfs(t *testing.T) {
	ob := singboxOutbound(t, map[string]any{
		"type": "hysteria2", "server": "1.2.3.4", "port": 443, "password": "pw",
		"obfs": "salamander", "obfs-password": "secret",
	})
	obfs, ok := ob["obfs"].(map[string]any)
	if !ok {
		t.Fatalf("hysteria2 的 obfs 未输出，实际 %v", ob)
	}
	if obfs["type"] != "salamander" {
		t.Errorf("obfs.type 错误: %v", obfs["type"])
	}
	if obfs["password"] != "secret" {
		t.Errorf("obfs.password 错误: %v", obfs["password"])
	}
}

// TestSingBoxHttpUpgrade 锁定 httpupgrade 传输，此前落进 default 被静默降级成裸 TCP。
func TestSingBoxHttpUpgrade(t *testing.T) {
	ob := singboxOutbound(t, map[string]any{
		"type": "vless", "server": "1.2.3.4", "port": 443, "uuid": "u",
		"network": "httpupgrade",
		"ws-opts": map[string]any{"path": "/up", "headers": map[string]any{"Host": "h.com"}},
	})
	tr, ok := ob["transport"].(map[string]any)
	if !ok {
		t.Fatalf("httpupgrade 未产出 transport，实际 %v", ob)
	}
	if tr["type"] != "httpupgrade" {
		t.Errorf("transport.type 应为 httpupgrade，实际 %v", tr["type"])
	}
	if tr["path"] != "/up" {
		t.Errorf("transport.path 错误: %v", tr["path"])
	}
}

// TestSingBoxReality 锁定 reality-opts → tls.reality 的映射。
func TestSingBoxReality(t *testing.T) {
	ob := singboxOutbound(t, map[string]any{
		"type": "vless", "server": "1.2.3.4", "port": 443, "uuid": "u", "tls": true,
		"reality-opts": map[string]any{"public-key": "PBK", "short-id": "sid"},
	})
	tls, ok := ob["tls"].(map[string]any)
	if !ok {
		t.Fatalf("缺少 tls: %v", ob)
	}
	reality, ok := tls["reality"].(map[string]any)
	if !ok {
		t.Fatalf("缺少 tls.reality: %v", tls)
	}
	if reality["public_key"] != "PBK" {
		t.Errorf("public_key 错误: %v", reality["public_key"])
	}
	if reality["short_id"] != "sid" {
		t.Errorf("short_id 错误: %v", reality["short_id"])
	}
}

// TestSingBoxRealityImpliesTLS 锁定「reality-opts 存在即隐含 TLS」：
// 解析层只在 security == "tls" 时补 tls 字段，所以带 reality 的节点常常没有
// tls:true。此前 buildSingBoxTLS 直接返回 nil，reality 字段整体丢失，
// outbound 被静默降级成明文 VLESS（语法合法但连不上，且无任何线索）。
func TestSingBoxRealityImpliesTLS(t *testing.T) {
	ob := singboxOutbound(t, map[string]any{
		"type": "vless", "server": "1.2.3.4", "port": 443, "uuid": "u",
		"reality-opts": map[string]any{"public-key": "PBK", "short-id": "sid"},
	})
	tls, ok := ob["tls"].(map[string]any)
	if !ok {
		t.Fatalf("reality 节点缺 tls 对象（被降级成明文）: %v", ob)
	}
	reality, ok := tls["reality"].(map[string]any)
	if !ok || reality["public_key"] != "PBK" {
		t.Fatalf("reality 字段丢失: %v", tls)
	}
}

// TestLineFormatsSanitizeServerAndCipher 锁定 FIX-04 的 CAND-06 剩余部分。
func TestLineFormatsSanitizeServerAndCipher(t *testing.T) {
	raw := map[string]any{
		"type": "ss", "server": "1.2.3.4,evil=true", "port": 8388,
		"cipher": "aes-128-gcm,injected=1", "password": "pw",
	}
	for _, target := range []string{"surge", "loon", "qx"} {
		out, err := Produce([]model.Proxy{model.Normalize(raw)}, target, Options{})
		if err != nil {
			t.Fatalf("[%s] Produce 失败: %v", target, err)
		}
		body := string(out)
		// 断言：恶意值里的逗号必须已被转义成 %2C。
		// 名字侧（sanitizeLineName）与值侧（sanitizeLineValue）都做这一层，
		// 所以整行里不该出现「未转义的原始逗号紧跟结构关键字」的形态。
		// 注意不能简单断言 body 不含 ",evil"——名字里本来就会带
		// "1.2.3.4%2Cevil=true"，那是已转义的正确结果。
		if strings.Contains(body, "1.2.3.4,evil") {
			t.Errorf("[%s] server 里的逗号未转义（名字或值位置）: %s", target, body)
		}
		if strings.Contains(body, "aes-128-gcm,injected") {
			t.Errorf("[%s] cipher 里的逗号未转义: %s", target, body)
		}
		// 真正的判据：按结构字符切分后，不该出现 evil= / injected= 这样的独立键。
		// 注意不能只搜 "evil=true"——它可能（且应该）作为某个字段值的一部分
		// 出现，形如 "1.2.3.4%2Cevil=true"，那是已经转义过的正确结果。
		for _, seg := range strings.FieldsFunc(body, func(r rune) bool { return r == ',' || r == '=' }) {
			seg = strings.TrimSpace(seg)
			if seg == "evil" || seg == "injected" {
				t.Errorf("[%s] 逗号切割后出现了注入的键 %q: %s", target, seg, body)
			}
		}
	}
}
