package parse

import "testing"

// 回归 proxy-config-3：hy2 / wg 是输入侧的协议别名，mihomo 的 proxy 类型
// 注册表里没有它们。只归一字段名而不归一 type，坏 type 会被免检直通写进
// all.yaml，客户端整份配置加载失败。与 https 归一为 http 同理。
func TestNormalizeNodeCanonicalizesProtocolAliases(t *testing.T) {
	tests := []struct {
		name     string
		typ      string
		wantType string
		extra    map[string]any
	}{
		{
			name:     "hy2 归一为 hysteria2",
			typ:      "hy2",
			wantType: "hysteria2",
			extra:    map[string]any{"obfs_password": "pw"},
		},
		{
			name:     "wg 归一为 wireguard",
			typ:      "wg",
			wantType: "wireguard",
			extra:    map[string]any{"private-key": "priv", "public-key": "pub"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := map[string]any{
				"type":   tt.typ,
				"server": "1.2.3.4",
				"port":   443,
				"name":   "n",
			}
			for k, v := range tt.extra {
				m[k] = v
			}
			if !NormalizeNode(m) {
				t.Fatalf("%s 节点应判为有效", tt.typ)
			}
			if got := m["type"]; got != tt.wantType {
				t.Errorf("type = %v，期望归一为标准名 %s", got, tt.wantType)
			}
			// 归一 type 不能顺手丢掉其它字段。
			if got := m["server"]; got != "1.2.3.4" {
				t.Errorf("server = %v，期望保留 1.2.3.4", got)
			}
			if got := m["name"]; got != "n" {
				t.Errorf("name = %v，期望保留 n", got)
			}
		})
	}
}

// WireGuard 缺公私钥时的拦截不能被 type 归一覆盖：顺序必须是
// 先归一为 wireguard，再在参数不全时改判 invalid。
func TestNormalizeNodeWireguardMissingKeyStillInvalid(t *testing.T) {
	m := map[string]any{
		"type":   "wg",
		"server": "1.2.3.4",
		"port":   51820,
		"name":   "n",
	}
	if NormalizeNode(m) {
		t.Fatal("缺公私钥的 wg 节点应判为无效")
	}
	if got := m["type"]; got != "invalid" {
		t.Errorf("type = %v，期望 invalid", got)
	}
}
