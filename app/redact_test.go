package app

import (
	"strings"
	"testing"
)

// mustRestore 是测试里的还原调用：正常输入不应返回错误。
func mustRestore(t *testing.T, submitted, onDisk string) string {
	t.Helper()
	got, err := restoreRedactedSecrets(submitted, onDisk)
	if err != nil {
		t.Fatalf("restoreRedactedSecrets 意外失败: %v", err)
	}
	return got
}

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
	restored := mustRestore(t, submitted, onDisk)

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
	got := mustRestore(t, submitted, onDisk)
	if !strings.Contains(got, "brand-new-key") {
		t.Errorf("用户新填的密钥应生效，实际:\n%s", got)
	}
	if strings.Contains(got, "old-key-value") {
		t.Errorf("不应回退成磁盘旧值，实际:\n%s", got)
	}
}

// TestRedactSubscriptionKey 锁定新字段的脱敏：
// subscription-key 与 api-key 一样会经 /api/config 下发给前端，
// 不脱敏就等于把它明文写进每一次 GET 响应与浏览器内存。
//
// 同时验证两个键不会互相误伤：`api-key` 的正则若写成不带行首锚定的
// 子串匹配，会把 `subscription-key:` 里的 `-key` 也一起换成占位符。
func TestRedactSubscriptionKey(t *testing.T) {
	src := "api-key: admin-secret-value\n" +
		"subscription-key: sub-secret-value\n" +
		"listen-port: \":8199\"\n"

	got := redactConfigSecrets(src)

	if strings.Contains(got, "admin-secret-value") {
		t.Errorf("api-key 应被脱敏，实际:\n%s", got)
	}
	if strings.Contains(got, "sub-secret-value") {
		t.Errorf("subscription-key 应被脱敏，实际:\n%s", got)
	}
	// 键名本身必须完整保留，否则 YAML 结构会被破坏
	if !strings.Contains(got, "api-key: ") {
		t.Errorf("api-key 键名不应被破坏，实际:\n%s", got)
	}
	if !strings.Contains(got, "subscription-key: ") {
		t.Errorf("subscription-key 键名不应被破坏（可能被 api-key 的规则误伤），实际:\n%s", got)
	}
	if !strings.Contains(got, "\":8199\"") {
		t.Errorf("非敏感字段不应被改动，实际:\n%s", got)
	}
}

// TestRestoreSubscriptionKey 锁定还原成对：
// 读时脱敏、存时还原，两者必须覆盖同一批键，否则保存会写进占位符。
func TestRestoreSubscriptionKey(t *testing.T) {
	onDisk := "api-key: admin-real\nsubscription-key: sub-real\n"
	submitted := "api-key: " + redactedPlaceholder + "\nsubscription-key: " + redactedPlaceholder + "\n"

	got := mustRestore(t, submitted, onDisk)

	if !strings.Contains(got, "admin-real") {
		t.Errorf("api-key 应还原，实际:\n%s", got)
	}
	if !strings.Contains(got, "sub-real") {
		t.Errorf("subscription-key 应还原，实际:\n%s", got)
	}
	if strings.Contains(got, redactedPlaceholder) {
		t.Errorf("还原后不应残留占位符，实际:\n%s", got)
	}
}
