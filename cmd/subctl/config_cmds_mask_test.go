package main

import (
	"reflect"
	"strings"
	"testing"
)

func TestSensitiveKeyPath(t *testing.T) {
	for _, p := range []string{"api-key", "subscription-key", "github-token", "groups.0.share-password", "APIKey"} {
		if !isSensitiveKeyPath(p) {
			t.Errorf("应为敏感键: %s", p)
		}
	}
	for _, p := range []string{"listen-port", "groups.0.name", "timeout"} {
		if isSensitiveKeyPath(p) {
			t.Errorf("不应为敏感键: %s", p)
		}
	}
	if got := maskIfSensitive("api-key", "supersecretvalue1234"); got == "supersecretvalue1234" {
		t.Error("敏感值必须脱敏")
	}
	if got := maskIfSensitive("listen-port", ":8199"); got != ":8199" {
		t.Errorf("非敏感值不应改变，得到 %q", got)
	}
}

// GLUE-8 回归：切片字段（sub-urls/groups.0.urls）经 maskSensitiveValue 不得原样打印 ?token=。
func TestMaskSensitiveValueRedactsSliceURLs(t *testing.T) {
	urls := []string{"https://example.com/sub?token=SECRET", "https://b.example.com/y.yaml?token=SECRET2"}
	out := maskSensitiveValue(reflect.ValueOf(urls), "sub-urls")
	raw, err := yamlMarshal(out)
	if err != nil {
		t.Fatalf("序列化脱敏结果失败: %v", err)
	}
	s := strings.TrimSpace(raw)
	if strings.Contains(s, "SECRET") {
		t.Errorf("切片 URL 的 token 必须剥离，得到 %q", s)
	}
	// 标量敏感键行为不变。
	if got := maskSensitiveValue(reflect.ValueOf("supersecretvalue1234"), "api-key"); got == "supersecretvalue1234" {
		t.Error("标量敏感值必须脱敏")
	}
	// 标量普通字符串不变（无 query 时）。
	if got := maskSensitiveValue(reflect.ValueOf(":8199"), "listen-port"); got != ":8199" {
		t.Errorf("普通标量不应改变，得到 %v", got)
	}
}
