package proxies

// 本文件锁定 stripQuery 对 userinfo-as-token 的脱敏（CAND-23，2026-12-04）。
//
// url.Redacted() 只遮 `user:pass` 的密码位，对 `https://<token>@host/`
// 原样返回。机场常用这种形态，token 会顺着 sub_url 进 history.yaml。

import (
	"strings"
	"testing"
)

func TestStripQueryDropsUserinfoToken(t *testing.T) {
	cases := []struct {
		in        string
		forbidden string // 输出里不得出现
		want      string
	}{
		{"https://secrettoken@host/sub", "secrettoken", "https://host/sub"},
		{"https://user:pass@host/sub", "pass", "https://host/sub"},
		{"https://host/sub?token=abc", "token=abc", "https://host/sub"},
		{"https://secrettoken@host/sub?token=abc", "secrettoken", "https://host/sub"},
	}
	for _, c := range cases {
		got := stripQuery(c.in)
		if strings.Contains(got, c.forbidden) {
			t.Errorf("凭据泄漏:\n  输入 %s\n  输出 %s", c.in, got)
		}
		if got != c.want {
			t.Errorf("脱敏结果不符:\n  输入 %s\n  期望 %s\n  实际 %s", c.in, c.want, got)
		}
	}
}

// TestStripQueryParseFailureStripsUserinfo 回归 PROXY-8：解析失败且含 @ 时不得原样返回凭据。
func TestStripQueryParseFailureStripsUserinfo(t *testing.T) {
	// 畸形串触发 url.Parse 失败：userinfo 在 @ 左侧，凭据不得出现在输出。
	got := stripQuery("https://<token>@host/[畸形")
	if strings.Contains(got, "<token>") || strings.Contains(got, "@") {
		t.Errorf("解析失败时 userinfo 凭据泄漏: %q", got)
	}
	if got != "https://host" {
		t.Errorf("期望抽取 scheme://host，实际 %q", got)
	}
	// 带 ? 无 @ 的失败串仍按首个 ? 截断（既有行为不变）。
	got2 := stripQuery("https://host/[畸形?token=abc")
	if strings.Contains(got2, "token=abc") {
		t.Errorf("查询串未截断: %q", got2)
	}
	// 合法 URL 行为不变在上方用例已覆盖。
}

// TestStripQueryKeepsFragment 碎片段要保留（组间引用用 #tag 标记来源）。
func TestStripQueryKeepsFragment(t *testing.T) {
	got := stripQuery("https://host/sub?token=abc#tag")
	if !strings.HasSuffix(got, "#tag") {
		t.Errorf("fragment 被误删: %s", got)
	}
	if strings.Contains(got, "token=abc") {
		t.Errorf("查询串凭据未清: %s", got)
	}
}
