package proxies

// 本文件锁定日期占位符不撞 percent-encoding（CAND-22，2026-12-04）。
//
// 裸 `%d`/`%m`/`%y` 正则会把 `%d0%bf` 这类 UTF-8 percent-encoded 序列的
// 前两字符当成占位符替换掉，URL 直接损坏。机场订阅地址含 percent-encoded
// 路径是常态，不是理论风险。

import (
	"strings"
	"testing"
	"time"
)

func TestBareDateCodeDoesNotEatPercentEncoding(t *testing.T) {
	now := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)

	cases := []struct {
		in       string
		mustKeep string // 必须原样保留的子串
	}{
		{"https://x/sub?x=%d0%bf%d1%81", "%d0%bf%d1%81"},
		{"https://x/sub?x=%d1%81%d0%b5", "%d1%81%d0%b5"},
		{"https://x/sub?x=%d9%85", "%d9%85"},
	}

	for _, c := range cases {
		got := replaceDatePlaceholders(c.in, now)
		if !strings.Contains(got, c.mustKeep) {
			t.Errorf("percent-encoded 序列被误替换:\n  输入 %s\n  输出 %s", c.in, got)
		}
		if got != c.in {
			t.Errorf("纯 percent-encoded URL 不该被改动:\n  输入 %s\n  输出 %s", c.in, got)
		}
	}
}

// TestBareDateCodeStillReplacesRealPlaceholders 确认修复没有废掉功能。
func TestBareDateCodeStillReplacesRealPlaceholders(t *testing.T) {
	now := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)

	cases := []struct{ in, want string }{
		{"https://x/sub?day=%d", "https://x/sub?day=04"},
		{"https://x/sub?d=%d&k=1", "https://x/sub?d=04&k=1"}, // 尾随字符必须保留
		{"https://x/sub?m=%m", "https://x/sub?m=12"},
		// 裸 %y 在 (?i) 下被四位年份的 %Y 先匹配（既有行为），产出四位年份
		{"https://x/sub?y=%y", "https://x/sub?y=2026"},
		// 组合形式仍由长匹配处理
		{"https://x/%Y%m%d/sub", "https://x/20261204/sub"},
		// 裸码相邻连写：必须得到 1204，不能残留中间那个 %
		{"https://x/%m%d", "https://x/1204"},
		{"https://x/%d%m", "https://x/0412"},
		{"https://x/%m%d.txt", "https://x/1204.txt"},
		{"https://x/%d0", "https://x/%d0"},
	}
	for _, c := range cases {
		if got := replaceDatePlaceholders(c.in, now); got != c.want {
			t.Errorf("占位符替换错误:\n  输入 %s\n  期望 %s\n  实际 %s", c.in, c.want, got)
		}
	}
}

// TestHasDatePlaceholderIgnoresPercentEncoding 确认检测与替换口径一致。
func TestHasDatePlaceholderIgnoresPercentEncoding(t *testing.T) {
	if hasDatePlaceholder("https://x/sub?x=%d0%bf%d1%81") {
		t.Error("纯 percent-encoded URL 被误判为含日期占位符")
	}
	if !hasDatePlaceholder("https://x/sub?day=%d") {
		t.Error("真实占位符未被识别")
	}
}
