package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// assertNoSecret 断言脱敏结果（任意类型）序列化后不含凭据原文。
func assertNoSecret(t *testing.T, v any) {
	t.Helper()
	raw, err := yamlMarshal(v)
	if err != nil {
		t.Fatalf("序列化脱敏结果失败: %v", err)
	}
	if strings.Contains(raw, "SIGSECRET") {
		t.Errorf("凭据未剥离: %q", strings.TrimSpace(raw))
	}
}

// F1：整型写入必须按目标宽度判溢出，不能先 ParseInt64 再 Convert 静默截断。
func TestSetScalarRejectsIntegerOverflow(t *testing.T) {
	var i32 int32
	if err := setScalar(reflect.ValueOf(&i32).Elem(), "2147483648"); err == nil {
		t.Error("int32 上界+1 应报溢出")
	}
	if i32 != 0 {
		t.Errorf("溢出时不得写入，实际 %d", i32)
	}
	if err := setScalar(reflect.ValueOf(&i32).Elem(), "-2147483648"); err != nil || i32 != -2147483648 {
		t.Errorf("int32 下界应写入，err=%v val=%d", err, i32)
	}
	var i8 int8
	if err := setScalar(reflect.ValueOf(&i8).Elem(), "128"); err == nil {
		t.Error("int8 上界+1 应报溢出")
	}
	if err := setScalar(reflect.ValueOf(&i8).Elem(), "-129"); err == nil {
		t.Error("int8 下界-1 应报溢出")
	}
	if err := setScalar(reflect.ValueOf(&i8).Elem(), "127"); err != nil || i8 != 127 {
		t.Errorf("int8 上界应写入，err=%v val=%d", err, i8)
	}
	var i64 int64
	if err := setScalar(reflect.ValueOf(&i64).Elem(), "9223372036854775808"); err == nil {
		t.Error("int64 上界+1 应报溢出")
	}

	// 真实路径：groups.0.success-limit 是 *int32，越界必须拒绝且文件逐字不变。
	dir := t.TempDir()
	p := filepath.Join(dir, "config.yaml")
	body := "listen-port: ':8199'\n" +
		"api-key: 'k1234567890'\n" +
		"subscription-key: 'sub-1234567890'\n" +
		"groups:\n" +
		"  - name: g1\n" +
		"    urls: ['https://example.com/a.yaml']\n" +
		"    success-limit: 10\n"
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	captureExit(t)
	if got := runCLI([]string{"subctl", "--config", p, "set", "groups.0.success-limit", "2147483648"}); got == 0 {
		t.Fatal("int32 越界 set 应非零退出")
	}
	raw, _ := os.ReadFile(p)
	if string(raw) != body {
		t.Errorf("越界被拒后文件应不变，实际:\n%s", raw)
	}
	if got := runCLI([]string{"subctl", "--config", p, "set", "groups.0.success-limit", "100"}); got != 0 {
		t.Fatalf("正常值应写入，退出码 %d", got)
	}
	cfg, err := loadConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Groups) != 1 || cfg.Groups[0].SuccessLimit == nil || *cfg.Groups[0].SuccessLimit != 100 {
		t.Errorf("正常值应落盘为 100，实际 %+v", cfg.Groups)
	}
}

// F2：带数字下标的 URL 字段路径同样要剥 query（signature 不是凭据键，
// 只能靠 URL 字段判据；修复前 groups.0.urls.0 归一失败会原样输出）。
func TestMaskSensitiveValueRedactsIndexedURLPaths(t *testing.T) {
	const sample = "https://example.com/sub?signature=SIGSECRET"

	assertNoSecret(t, maskSensitiveValue(reflect.ValueOf([]string{sample}), "sub-urls"))
	assertNoSecret(t, maskSensitiveValue(reflect.ValueOf([]string{sample}), "groups.0.urls"))
	assertNoSecret(t, maskSensitiveValue(reflect.ValueOf(sample), "groups.0.urls.0"))
	assertNoSecret(t, maskSensitiveValue(reflect.ValueOf(sample), "sub-urls.1"))

	// 非 URL 字段不得因本次归一被误剥非凭据 query。
	if got := maskSensitiveValue(reflect.ValueOf(sample), "remark"); got != sample {
		t.Errorf("普通字段不应剥非凭据 query，得到 %v", got)
	}
	// map 分支保持既有行为：按键名判 URL 字段。
	assertNoSecret(t, maskSensitiveValue(reflect.ValueOf(map[string]any{"urls": []any{sample}}), "groups.0"))
}

// F3：listen-port 的严格解析必须同时约束 validate/set 与运行期取值。
func TestListenPortValidatedAtBothEntries(t *testing.T) {
	for _, bad := range []string{":70000", ":abc"} {
		cfg := &config.Config{
			ListenPort: bad, APIKey: "k1234567890",
			Groups: []config.GroupConfig{{Name: "g1", URLs: []string{"https://example.com/a.yaml"}}},
		}
		if !containsProblem(collectProblems(cfg), "listen-port") {
			t.Errorf("listen-port %q 应被判问题，problems=%v", bad, collectProblems(cfg))
		}
		if err := validateGroupsForSave(cfg); err == nil {
			t.Errorf("listen-port %q 保存前应被拒", bad)
		}
	}

	body := "listen-port: ':8199'\n" +
		"api-key: 'k1234567890'\n" +
		"groups:\n" +
		"  - name: g1\n" +
		"    urls: ['https://example.com/a.yaml']\n"
	p := writeTempConfig(t, body)
	captureExit(t)
	if got := runCLI([]string{"subctl", "--config", p, "validate"}); got != 0 {
		t.Fatalf("合法端口 validate 应通过，退出码 %d", got)
	}
	if got := runCLI([]string{"subctl", "--config", p, "set", "listen-port", ":70000"}); got == 0 {
		t.Fatal("越界端口 set 应非零退出")
	}
	raw, _ := os.ReadFile(p)
	if string(raw) != body {
		t.Errorf("被拒后文件应不变，实际:\n%s", raw)
	}
	if got := runCLI([]string{"subctl", "--config", p, "set", "listen-port", ":18299"}); got != 0 {
		t.Fatalf("合法端口 set 应成功，退出码 %d", got)
	}

	badPath := writeTempConfig(t, "listen-port: ':70000'\napi-key: 'k1234567890'\ngroups:\n  - name: g1\n    urls: ['https://example.com/a.yaml']\n")
	if got := runCLI([]string{"subctl", "--config", badPath, "validate"}); got != 2 {
		t.Errorf("越界端口 validate 应以退出码 2 报问题，实际 %d", got)
	}
}
