package utils

import "testing"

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
