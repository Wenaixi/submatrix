package parse

import (
	"strings"
	"testing"
)

// PP-7：sing-box hysteria2 的 obfs 是 {type, password} 对象，mihomo 只在
// obfs（类型名）非空时才启用混淆。只搬 password 会让节点按无混淆连接、必然失败。
func TestSingBoxHysteria2ObfsType(t *testing.T) {
	outbounds := []any{map[string]any{
		"type":        "hysteria2",
		"server":      "1.2.3.4",
		"server_port": 443,
		"password":    "pw",
		"tag":         "h",
		"obfs":        map[string]any{"type": "salamander", "password": "obpw"},
	}}
	nodes := ConvertSingBoxOutbounds(outbounds)
	if len(nodes) != 1 {
		t.Fatalf("期望 1 个节点，实际 %d", len(nodes))
	}
	if got := nodes[0]["obfs"]; got != "salamander" {
		t.Errorf("obfs = %v，期望 salamander（缺类型名时 mihomo 忽略混淆）", got)
	}
	if got := nodes[0]["obfs-password"]; got != "obpw" {
		t.Errorf("obfs-password = %v，期望 obpw", got)
	}
}

// PP-8：裸 IPv6 不是 host:port，不能被最后一个冒号切开。
func TestSplitHostPortLooseBareIPv6(t *testing.T) {
	tests := []struct {
		in       string
		wantHost string
		wantPort string
	}{
		{"2001:db8::1", "2001:db8::1", ""},
		{"::1", "::1", ""},
		{"2001:db8::1:8080", "2001:db8::1:8080", ""}, // 无方括号时按裸 IPv6 处理
		{"[2001:db8::1]:8080", "2001:db8::1", "8080"},
		{"example.com:443", "example.com", "443"},
		{"1.2.3.4:1080", "1.2.3.4", "1080"},
		{"", "", ""},
	}
	for _, tt := range tests {
		host, port := SplitHostPortLoose(tt.in)
		if host != tt.wantHost || port != tt.wantPort {
			t.Errorf("SplitHostPortLoose(%q) = (%q, %q)，期望 (%q, %q)",
				tt.in, host, port, tt.wantHost, tt.wantPort)
		}
	}
}

// PP-9：server 用去空白后的值校验，写回产物时也必须是去空白后的值。
func TestNormalizeNodeTrimsServerAndName(t *testing.T) {
	m := map[string]any{
		"type":   "ss",
		"server": " 1.2.3.4 ",
		"port":   443,
		"name":   123,
	}
	if !NormalizeNode(m) {
		t.Fatal("节点应判为有效")
	}
	if got := m["server"]; got != "1.2.3.4" {
		t.Errorf("server = %q，期望去空白后的 1.2.3.4", got)
	}
	if got := m["name"]; got != "123" {
		t.Errorf("name = %v (%T)，期望归一为字符串 \"123\"", got, got)
	}
}

// PP-10：是 Clash YAML 但语法损坏时，错误里要保留 YAML 解析信息，
// 不能只剩「未知格式」而无法与「不是订阅」区分。
func TestUnknownFormatKeepsYAMLError(t *testing.T) {
	data := []byte("proxies:\n  - {name: a, type: ss, server: 1.2.3.4, port: 443\n")
	_, err := ParseSubscriptionData(data, "https://example.com/sub")
	if err == nil {
		t.Fatal("损坏的 YAML 应返回错误")
	}
	if !strings.Contains(err.Error(), "未知格式") {
		t.Errorf("错误应仍可被识别为未知格式：%v", err)
	}
	if err.Error() == "未知格式" {
		t.Errorf("YAML 错误被丢弃，只剩未知格式")
	}
}

// PP-10（流式主路径）：同样的损坏 YAML 经流式入口也要保留 YAML 错误。
func TestUnknownFormatKeepsYAMLErrorStream(t *testing.T) {
	data := []byte("proxies:\n  - {name: a, type: ss, server: 1.2.3.4, port: 443\n")
	_, err := ParseSubscriptionDataStream(data, "https://example.com/sub", func(map[string]any) bool { return true })
	if err == nil {
		t.Fatal("损坏的 YAML 应返回错误")
	}
	if !strings.Contains(err.Error(), "未知格式") {
		t.Errorf("错误应仍可被识别为未知格式：%v", err)
	}
	if err.Error() == "未知格式" {
		t.Errorf("YAML 错误被丢弃，只剩未知格式")
	}
}
