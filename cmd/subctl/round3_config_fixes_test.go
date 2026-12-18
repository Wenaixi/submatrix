package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// R3-3：disabled 无 URL 组不参与「无源」问题；全局 sub-urls 仅在无组时校验。
func TestDisabledEmptyURLGroupDoesNotBlockSaves(t *testing.T) {
	body := "listen-port: ':8199'\n" +
		"api-key: 'k1234567890'\n" +
		"subscription-key: 'sub-1234567890'\n" +
		"groups:\n" +
		"  - name: disabled-empty\n" +
		"    enabled: false\n" +
		"  - name: g2\n" +
		"    enabled: true\n" +
		"    urls: ['https://example.com/a.yaml']\n"
	captureExit(t)

	// validate 不应因禁用空 URL 组 exit 2。
	p := writeTempConfig(t, body)
	if got := runCLI([]string{"subctl", "--config", p, "validate"}); got != 0 {
		t.Fatalf("含禁用空 URL 组的配置 validate 应通过，退出码 %d", got)
	}
	cfg, err := loadConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(collectProblems(cfg)) != 0 {
		t.Fatalf("含禁用空 URL 组不应有 problems，实际 %v", collectProblems(cfg))
	}

	// toggle 其它组成功。
	p = writeTempConfig(t, body)
	if got := runCLI([]string{"subctl", "--config", p, "groups", "toggle", "g2", "false"}); got != 0 {
		t.Fatalf("禁用空 URL 组存在时 toggle 另一组应成功，退出码 %d", got)
	}

	// set 无关字段成功。
	p = writeTempConfig(t, body)
	if got := runCLI([]string{"subctl", "--config", p, "set", "listen-port", ":18299"}); got != 0 {
		t.Fatalf("禁用空 URL 组存在时 set 无关字段应成功，退出码 %d", got)
	}

	// enabled 空 URL 组仍报错。
	enabledBody := "listen-port: ':8199'\n" +
		"api-key: 'k1234567890'\n" +
		"subscription-key: 'sub-1234567890'\n" +
		"groups:\n" +
		"  - name: enabled-empty\n" +
		"    enabled: true\n"
	p = writeTempConfig(t, enabledBody)
	if got := runCLI([]string{"subctl", "--config", p, "validate"}); got == 0 {
		t.Fatal("启用空 URL 组 validate 应失败")
	}
	cfg, err = loadConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	if !containsProblem(collectProblems(cfg), "没有任何订阅 URL") {
		t.Errorf("启用空 URL 组应报无订阅 URL，实际 %v", collectProblems(cfg))
	}

	// 全局 sub-urls 仅在 len(groups)==0 时校验。
	withGroup := &config.Config{
		ListenPort: ":8199", APIKey: "k1234567890", SubscriptionKey: "sub-1234567890",
		SubUrls: []string{"file:///etc/passwd"},
		Groups:  []config.GroupConfig{{Name: "g1", URLs: []string{"https://example.com/a.yaml"}}},
	}
	if containsProblem(collectProblems(withGroup), "全局 sub-urls 不合法") {
		t.Errorf("有分组时全局 sub-urls 不应被校验，problems=%v", collectProblems(withGroup))
	}
	noGroup := &config.Config{
		ListenPort: ":8199", APIKey: "k1234567890", SubscriptionKey: "sub-1234567890",
		SubUrls: []string{"file:///etc/passwd"},
	}
	if !containsProblem(collectProblems(noGroup), "全局 sub-urls 不合法") {
		t.Errorf("无分组时全局 sub-urls 应逐条校验，problems=%v", collectProblems(noGroup))
	}
}

// R3-4：凭据键补 code/session、键名解码、片段凭据剥除、YAML 键归一判敏感。
func TestRedactCredentialKeysAndFragments(t *testing.T) {
	// 片段里的凭据键按凭据口径剥掉。
	if got := stripURLQueryForRedact("x#token=1"); got != "x" {
		t.Errorf("x#token=1 应剥片段，得到 %q", got)
	}
	for _, in := range []string{"/a?code=v", "/a?session=v", "/a?%61pi_key=v"} {
		if got := stripURLQueryForRedact(in); got != "/a" {
			t.Errorf("凭据键查询 %q 应剥 query，得到 %q", in, got)
		}
	}
	// YAML 键去 -/_ 后等值判定：apiKey/api-key/api_key 均敏感。
	for _, k := range []string{"apiKey", "api-key", "api_key", "subscriptionKey", "s3AccessId"} {
		if !isSensitiveYAMLKey(k) {
			t.Errorf("应为敏感键: %s", k)
		}
	}
	if isSensitiveYAMLKey("max-tokens") {
		t.Error("max-tokens 不应被误判为敏感键")
	}
	if got := stripURLQueryForRedact("/a?max-tokens=5"); got != "/a?max-tokens=5" {
		t.Errorf("max-tokens 不应被掩，得到 %q", got)
	}
	out := redactYAMLValue(map[string]any{"max-tokens": "5", "remark": "x#token=1"})
	m := out.(map[string]any)
	if m["max-tokens"] != "5" {
		t.Errorf("max-tokens 值不应被掩，得到 %v", m["max-tokens"])
	}
	if m["remark"] != "x" {
		t.Errorf("非 URL 字段片段凭据应剥除，得到 %q", m["remark"])
	}
}

// R3-6：unknownNestedKeys 对解析失败/类型不符/切片超长 fail-closed；
// saveConfig 写前中止且原文件不变。
func TestUnknownNestedKeysFailClosedAndSaveAborts(t *testing.T) {
	base := func() *config.Config {
		return &config.Config{
			ListenPort: ":8199", APIKey: "k1234567890",
			Groups: []config.GroupConfig{{Name: "g1", URLs: []string{"https://example.com/a.yaml"}}},
		}
	}
	dir := t.TempDir()

	// 解析失败。
	p := filepath.Join(dir, "bad.yaml")
	badYAML := "listen-port: ':8199'\ngroups: [\n"
	if err := os.WriteFile(p, []byte(badYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := unknownNestedKeys([]byte(badYAML), base()); err == nil {
		t.Error("磁盘 YAML 解析失败应返回 error")
	}
	if err := saveConfig(p, base()); err == nil {
		t.Error("解析失败时 saveConfig 应中止")
	}
	if raw, _ := os.ReadFile(p); string(raw) != badYAML {
		t.Errorf("中止后文件应不变，实际:\n%s", raw)
	}

	// 类型不符：磁盘 groups 为 map，Marshal 为切片。
	p = filepath.Join(dir, "mismatch.yaml")
	mismatch := "listen-port: ':8199'\napi-key: 'k1234567890'\ngroups: {a: 1}\n"
	if err := os.WriteFile(p, []byte(mismatch), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := unknownNestedKeys([]byte(mismatch), base()); err == nil {
		t.Error("两棵树类型不符应返回 error")
	}
	if err := saveConfig(p, base()); err == nil {
		t.Error("类型不符时 saveConfig 应中止")
	}
	if raw, _ := os.ReadFile(p); string(raw) != mismatch {
		t.Errorf("中止后文件应不变，实际:\n%s", raw)
	}

	// 切片超长：磁盘两个组，cfg 只有一个组。
	p = filepath.Join(dir, "toolong.yaml")
	toolong := "listen-port: ':8199'\napi-key: 'k1234567890'\ngroups:\n" +
		"  - name: g1\n    urls: ['https://example.com/a.yaml']\n" +
		"  - name: g2\n    urls: ['https://example.com/b.yaml']\n"
	if err := os.WriteFile(p, []byte(toolong), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := unknownNestedKeys([]byte(toolong), base()); err == nil {
		t.Error("磁盘切片超长应返回 error")
	}
	if err := saveConfig(p, base()); err == nil {
		t.Error("切片超长时 saveConfig 应中止")
	}
	if raw, _ := os.ReadFile(p); string(raw) != toolong {
		t.Errorf("中止后文件应不变，实际:\n%s", raw)
	}
	// 错误信息应可读（指名切片/类型问题）。
	if _, err := unknownNestedKeys([]byte(toolong), base()); err == nil || !strings.Contains(err.Error(), "切片") {
		t.Errorf("切片超长错误应可读，err=%v", err)
	}
}
