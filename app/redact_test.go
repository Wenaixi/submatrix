package app

import (
	"strings"
	"testing"
)

// TestRedactRestoreRoundTrip 验证脱敏 → 前端原样提交 → 还原 这条链路，
// 关键点：占位符不能被当成真实值写进磁盘，用户新填的明文必须生效。
func TestRedactRestoreRoundTrip(t *testing.T) {
	onDisk := strings.Join([]string{
		"api-key: FAKE-test-key-000000000000",
		"github-token: ghp_secretvalue",
		"webdav-password: ''",
		"listen-port: \":8199\"",
	}, "\n")

	redacted := redactConfigSecrets(onDisk)
	if !strings.Contains(redacted, "api-key: "+redactedPlaceholder) {
		t.Fatalf("api-key 应被脱敏，实际:\n%s", redacted)
	}
	if strings.Contains(redacted, "FAKE-test-key-000000000000") {
		t.Error("脱敏后不应残留真实密钥")
	}
	// 空值不制造假密钥
	if !strings.Contains(redacted, "webdav-password: ''") {
		t.Error("空值应保持原样，不应被替换成占位符")
	}

	// 前端只改了 listen-port，其余原样带回
	submitted := strings.Replace(redacted, "listen-port: \":8199\"", "listen-port: \":8899\"", 1)
	restored := restoreRedactedSecrets(submitted, onDisk)

	if !strings.Contains(restored, "api-key: FAKE-test-key-000000000000") {
		t.Errorf("api-key 应还原成磁盘真实值，实际:\n%s", restored)
	}
	if strings.Contains(restored, redactedPlaceholder) {
		t.Errorf("还原后不应残留占位符，实际:\n%s", restored)
	}
	if !strings.Contains(restored, "listen-port: \":8899\"") {
		t.Errorf("用户改动的字段应保留，实际:\n%s", restored)
	}
}

// TestRestoreKeepsUserEditedSecret 用户主动填了新密钥时不能被磁盘旧值覆盖。
func TestRestoreKeepsUserEditedSecret(t *testing.T) {
	onDisk := "api-key: old-key-value\n"
	submitted := "api-key: brand-new-key\n"
	got := restoreRedactedSecrets(submitted, onDisk)
	if !strings.Contains(got, "brand-new-key") {
		t.Errorf("用户新填的密钥应生效，实际:\n%s", got)
	}
	if strings.Contains(got, "old-key-value") {
		t.Errorf("不应回退成磁盘旧值，实际:\n%s", got)
	}
}
