package utils

import (
	"reflect"
	"testing"
)

// TestGenerateProxyKeyDistinguishesCredentials 回归 PC-3+PC-23：
// 同密码异 username、同服异 obfs-password、异 reality short-id 必须指纹不同，否则会被去重合并丢节点。
func TestGenerateProxyKeyDistinguishesCredentials(t *testing.T) {
	base := map[string]any{"type": "ss", "server": "1.2.3.4", "port": 8388, "password": "pw", "username": "alice"}
	diffUser := map[string]any{"type": "ss", "server": "1.2.3.4", "port": 8388, "password": "pw", "username": "bob"}
	if GenerateProxyKey(base) == GenerateProxyKey(diffUser) {
		t.Fatal("同密码异 username 应指纹不同")
	}
	a := map[string]any{"type": "hysteria2", "server": "1.2.3.4", "port": 443, "password": "pw", "obfs-opts": map[string]any{"password": "x"}}
	b := map[string]any{"type": "hysteria2", "server": "1.2.3.4", "port": 443, "password": "pw", "obfs-opts": map[string]any{"password": "y"}}
	if GenerateProxyKey(a) == GenerateProxyKey(b) {
		t.Fatal("同服异 obfs-password 应指纹不同")
	}
	c := map[string]any{"type": "vless", "server": "1.2.3.4", "port": 443, "uuid": "u", "reality-opts": map[string]any{"public-key": "pk", "short-id": "01"}}
	d := map[string]any{"type": "vless", "server": "1.2.3.4", "port": 443, "uuid": "u", "reality-opts": map[string]any{"public-key": "pk", "short-id": "02"}}
	if GenerateProxyKey(c) == GenerateProxyKey(d) {
		t.Fatal("异 reality short-id 应指纹不同")
	}
	// 完全相同凭据必须仍可去重（返回同一节点，防误判增加节点数）
	nodes := []map[string]any{reflect.ValueOf(base).Interface().(map[string]any), base}
	if got := len(DeduplicateNodes(append([]map[string]any{}, nodes...))); got != 1 {
		t.Errorf("完全相同节点应合并为 1，实际 %d", got)
	}
}

// TestGenerateProxyKeyPreservesCredentialCase 固化「凭据大小写敏感」的语义。
//
// SS/Trojan/Hysteria 的 password 是大小写敏感的，仅大小写不同的两个账号
// 是两个不同节点。原实现对凭据统一 ToLower，会把它们合并成一个并丢弃其一，
// 与项目「同 IP 不同账号保留」的既定语义相反。
func TestGenerateProxyKeyPreservesCredentialCase(t *testing.T) {
	low := map[string]any{
		"type": "ss", "server": "1.2.3.4", "port": 8388, "password": "abcdef",
	}
	up := map[string]any{
		"type": "ss", "server": "1.2.3.4", "port": 8388, "password": "ABCDEF",
	}
	k1 := GenerateProxyKey(low)
	k2 := GenerateProxyKey(up)
	if k1 == k2 {
		t.Fatalf("大小写不同的密码应生成不同指纹，实际都是 %q", k1)
	}

	// 对照：完全相同的凭据必须生成相同指纹（去重仍要工作）
	same := map[string]any{
		"type": "SS", // type 大小写不敏感，应归一化
		"server": "1.2.3.4", "port": 8388, "password": "abcdef",
	}
	if GenerateProxyKey(same) != k1 {
		t.Errorf("相同凭据 + 仅 type 大小写不同，指纹应一致")
	}
}
