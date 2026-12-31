package producer_test

import "testing"

// TestStashVlessSNIAndServernameDirection 锁定 Stash VLESS 的 TLS 名字方向：
// 当前官方 stash.js 与 Stash 文档认 sni；官方对 servername 做 ??= 迁移到 sni
// 后删除 servername（已有 sni 优先）。vmess 仍是 sni → servername，不受影响。
// 先能红：旧实现 VLESS 与 vmess 同向把 sni 转成 servername，方向相反。
func TestStashVlessSNIAndServernameDirection(t *testing.T) {
	cases := []struct {
		name    string
		extra   map[string]any
		wantSNI string
	}{
		{
			name:    "仅 sni 原样保留",
			extra:   map[string]any{"sni": "keep.example.com"},
			wantSNI: "keep.example.com",
		},
		{
			name:    "仅 servername 迁移为 sni",
			extra:   map[string]any{"servername": "from.example.com"},
			wantSNI: "from.example.com",
		},
		{
			name:    "两者并存 sni 优先并删除 servername",
			extra:   map[string]any{"sni": "keep.example.com", "servername": "drop.example.com"},
			wantSNI: "keep.example.com",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := map[string]any{
				"name": "v", "type": "vless", "server": "1.2.3.4", "port": 443, "uuid": "u",
			}
			for k, v := range tc.extra {
				raw[k] = v
			}
			got := stashNode(t, raw)
			if got["sni"] != tc.wantSNI {
				t.Errorf("VLESS 应输出 sni=%q，实际 %v", tc.wantSNI, got["sni"])
			}
			if _, exists := got["servername"]; exists {
				t.Errorf("VLESS 输出不应含 servername，实际 %v", got["servername"])
			}
		})
	}
}
