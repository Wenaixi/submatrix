package main

import (
	"strings"
	"testing"
)

// r8glue-5 回归：整段脱敏递归 + URL 剥 query；单键脱敏维持既有。
func TestRedactYAMLValueRecursive(t *testing.T) {
	in := map[string]any{
		"api-key":        "supersecretvalue1234",
		"listen-port":    ":8199",
		"groups": []any{map[string]any{
			"name":           "g1",
			"share-password": "pw12345678",
			"urls":           []any{"https://example.com/sub?token=ABC123"},
		}},
		"nested": map[string]any{"github-token": "ghtoken123456789"},
	}
	out := redactYAMLValue(in).(map[string]any)
	if out["api-key"] == "supersecretvalue1234" {
		t.Error("api-key 必须脱敏")
	}
	if out["listen-port"] != ":8199" {
		t.Errorf("非敏感值不应改变，得到 %v", out["listen-port"])
	}
	g := out["groups"].([]any)[0].(map[string]any)
	if g["share-password"] == "pw12345678" {
		t.Error("嵌套 share-password 必须脱敏")
	}
	urls := g["urls"].([]any)[0].(string)
	if strings.Contains(urls, "token=") || strings.Contains(urls, "ABC123") {
		t.Errorf("URL query 必须剥离，得到 %q", urls)
	}
	if out["nested"].(map[string]any)["github-token"] == "ghtoken123456789" {
		t.Error("嵌套 github-token 必须脱敏")
	}
}

func TestRedactURLForPrintStripsQuery(t *testing.T) {
	got := redactURLForPrint("https://sub.example.com/x.yaml?token=SECRET&other=1")
	if strings.Contains(got, "SECRET") || strings.Contains(got, "?") {
		t.Errorf("validate 打印 URL 必须剥 query，得到 %q", got)
	}
	if got := redactURLForPrint("https://sub.example.com/x.yaml"); got != "https://sub.example.com/x.yaml" {
		t.Errorf("无 query 时应原样，得到 %q", got)
	}
}
