package producer

// 本文件锁定 sing-box 产物的五项格式加固（2026-12-19）：
//  1. 未知 uTLS 指纹不得原样透传（sing-box 会 FATAL）；
//  2. REALITY 恒写 utls（reality_client.go 强制 uTLS）；
//  3. reality 不写 spider_x（option/tls.go 无此字段，严格解码即 FATAL）；
//  4. hysteria2 的 obfs 只允许 salamander / gecko；
//  5. TUIC 无 uuid（v4 仅 token）整条跳过。
//
// 所有跳过都走 produceSingBox 既有计数 + slog.Warn 口径。

import (
	"encoding/json"
	"testing"

	"github.com/Wenaixi/submatrix/converter/model"
)

func singboxOutbounds(t *testing.T, raws ...map[string]any) []map[string]any {
	t.Helper()
	ps := make([]model.Proxy, 0, len(raws))
	for _, raw := range raws {
		ps = append(ps, model.Normalize(raw))
	}
	out, err := Produce(ps, "sing-box", Options{})
	if err != nil {
		t.Fatalf("Produce 失败: %v", err)
	}
	var doc struct {
		Outbounds []map[string]any `json:"outbounds"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatalf("输出不是合法 JSON: %v（%s）", err, out)
	}
	return doc.Outbounds
}

// TestSingBoxUTLSWhitelist 锁定白名单来源：sing-box 1.14.10
// common/tls/utls_client.go 的 uTLSClientHelloID switch。
func TestSingBoxUTLSWhitelist(t *testing.T) {
	for _, fp := range []string{
		"chrome", "firefox", "edge", "safari", "360", "qq", "ios", "android",
		"random", "randomized", "chrome_psk", "chrome_psk_shuffle",
		"chrome_padding_psk_shuffle", "chrome_pq", "chrome_pq_psk",
	} {
		if got := singBoxUTLSFingerprint(fp); got != fp {
			t.Errorf("支持集内的指纹 %q 被拒: %q", fp, got)
		}
	}
	if got := singBoxUTLSFingerprint(" Chrome "); got != "chrome" {
		t.Errorf("大小写/空白应归一为 chrome，得到 %q", got)
	}
	if got := singBoxUTLSFingerprint("unsafe"); got != "" {
		t.Errorf("unsafe 不在支持集内，应返回空串，得到 %q", got)
	}
}

// TestSingBoxUnknownUTLSFingerprintOmitted 锁定：未知指纹在非 REALITY 节点上
// 被省略而非透传，节点本身仍保留（utls 对普通 TLS 不是必需）。
func TestSingBoxUnknownUTLSFingerprintOmitted(t *testing.T) {
	obs := singboxOutbounds(t, map[string]any{
		"name": "unsafe-fp", "type": "vless", "server": "1.2.3.4", "port": 443,
		"uuid": "11111111-2222-3333-4444-555555555555", "tls": true,
		"client-fingerprint": "unsafe",
	})
	if len(obs) != 1 {
		t.Fatalf("普通 TLS 节点不应因未知指纹被丢弃，outbounds=%d", len(obs))
	}
	tls, _ := obs[0]["tls"].(map[string]any)
	if tls == nil {
		t.Fatalf("tls 对象应保留: %v", obs[0])
	}
	if v, ok := tls["utls"]; ok {
		t.Errorf("未知指纹 unsafe 不得写出 utls，得到 %v", v)
	}
}

// TestSingBoxRealityAlwaysHasUTLS 锁定 REALITY 恒写 utls：
// 未配置或配置了未知指纹时回退 chrome，合法指纹原样保留。
func TestSingBoxRealityAlwaysHasUTLS(t *testing.T) {
	cases := []struct {
		name string
		fp   string
		want string
	}{
		{"未配置指纹", "", "chrome"},
		{"未知指纹", "unsafe", "chrome"},
		{"合法指纹", "firefox", "firefox"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			raw := map[string]any{
				"type": "vless", "server": "1.2.3.4", "port": 443,
				"uuid": "11111111-2222-3333-4444-555555555555", "tls": true,
				"reality-opts": map[string]any{"public-key": "PBK"},
			}
			if c.fp != "" {
				raw["client-fingerprint"] = c.fp
			}
			obs := singboxOutbounds(t, raw)
			if len(obs) != 1 {
				t.Fatalf("outbounds=%d, want 1", len(obs))
			}
			tls, _ := obs[0]["tls"].(map[string]any)
			utls, ok := tls["utls"].(map[string]any)
			if !ok {
				t.Fatalf("REALITY 必须带 utls（reality_client.go 强制），得到 %v", tls)
			}
			if utls["enabled"] != true || utls["fingerprint"] != c.want {
				t.Errorf("utls = %v, want enabled=true fingerprint=%s", utls, c.want)
			}
		})
	}
}

// TestSingBoxRealityOmitsSpiderX 锁定 reality 不输出 spider_x。
func TestSingBoxRealityOmitsSpiderX(t *testing.T) {
	obs := singboxOutbounds(t, map[string]any{
		"type": "vless", "server": "1.2.3.4", "port": 443,
		"uuid": "11111111-2222-3333-4444-555555555555", "tls": true,
		"reality-opts": map[string]any{"public-key": "PBK", "short-id": "sid", "spider-x": "/spx"},
	})
	if len(obs) != 1 {
		t.Fatalf("outbounds=%d, want 1", len(obs))
	}
	tls, _ := obs[0]["tls"].(map[string]any)
	reality, _ := tls["reality"].(map[string]any)
	if reality == nil {
		t.Fatalf("应含 reality 对象: %v", tls)
	}
	if v, ok := reality["spider_x"]; ok {
		t.Errorf("spider_x 不得输出（sing-box 无此字段），得到 %v", v)
	}
	if reality["public_key"] != "PBK" || reality["short_id"] != "sid" {
		t.Errorf("合法 reality 字段丢失: %v", reality)
	}
}

// TestSingBoxSkipsUnknownHysteria2Obfs 锁定 obfs 枚举：非法类型整条跳过，
// 合法 gecko 正常输出。
func TestSingBoxSkipsUnknownHysteria2Obfs(t *testing.T) {
	obs := singboxOutbounds(t,
		map[string]any{
			"name": "bad-obfs", "type": "hysteria2", "server": "1.2.3.4",
			"port": 443, "password": "pw", "obfs": "unsafe-obfs",
		},
		map[string]any{
			"name": "gecko", "type": "hysteria2", "server": "5.6.7.8",
			"port": 443, "password": "pw", "obfs": "gecko", "obfs-password": "x",
		},
	)
	if len(obs) != 1 {
		t.Fatalf("坏 obfs 应整条跳过，outbounds=%d（want 1）", len(obs))
	}
	if obs[0]["tag"] != "gecko" {
		t.Errorf("保留的应是 gecko 节点，得到 %v", obs[0]["tag"])
	}
	obfs, _ := obs[0]["obfs"].(map[string]any)
	if obfs["type"] != "gecko" {
		t.Errorf("obfs.type 应为 gecko，得到 %v", obfs["type"])
	}
}

// TestSingBoxSkipsTUICWithoutUUID 锁定 TUIC v4（仅 token）整条跳过。
func TestSingBoxSkipsTUICWithoutUUID(t *testing.T) {
	obs := singboxOutbounds(t,
		map[string]any{
			"name": "v4-token", "type": "tuic", "server": "1.2.3.4",
			"port": 443, "token": "tok", "password": "pw",
		},
		map[string]any{
			"name": "v5", "type": "tuic", "server": "5.6.7.8", "port": 443,
			"uuid": "11111111-2222-3333-4444-555555555555", "password": "pw",
		},
	)
	if len(obs) != 1 {
		t.Fatalf("无 uuid 的 TUIC 应整条跳过，outbounds=%d（want 1）", len(obs))
	}
	if obs[0]["tag"] != "v5" {
		t.Errorf("保留的应是 v5 节点，得到 %v", obs[0]["tag"])
	}
}

// TestSingBoxValidNodesStillProduced 确认加固没有误伤正常节点。
func TestSingBoxValidNodesStillProduced(t *testing.T) {
	obs := singboxOutbounds(t,
		map[string]any{
			"name": "vless", "type": "vless", "server": "1.2.3.4", "port": 443,
			"uuid": "11111111-2222-3333-4444-555555555555", "tls": true,
			"client-fingerprint": "chrome",
		},
		map[string]any{
			"name": "hy2", "type": "hysteria2", "server": "5.6.7.8", "port": 443,
			"password": "pw", "obfs": "salamander", "obfs-password": "x",
		},
		map[string]any{
			"name": "tuic", "type": "tuic", "server": "9.9.9.9", "port": 443,
			"uuid": "11111111-2222-3333-4444-555555555555", "password": "pw",
		},
	)
	if len(obs) != 3 {
		t.Fatalf("合法节点应全部输出，outbounds=%d（want 3）", len(obs))
	}
	tls, _ := obs[0]["tls"].(map[string]any)
	utls, _ := tls["utls"].(map[string]any)
	if utls["fingerprint"] != "chrome" {
		t.Errorf("合法指纹 chrome 应原样输出，得到 %v", utls["fingerprint"])
	}
}
