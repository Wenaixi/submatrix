package proxies

import "testing"

// TestHasDatePlaceholderOnlyMatchesRealPlaceholders 固化 2026-12-01 修的误判。
//
// 原实现对整个 URL 做裸子串扫描（"mm"/"dd"/"yy"/"day"/"month" 等），
// 把大量正常订阅地址误判成含日期占位符。后果：
//   - fetch.go:480 的 fatal 短路被跳过（404/410 仍对所有代理策略重试，白等超时）
//   - 全部失败后返回 ErrIgnore，上游记成「日期占位符链接不可用」——
//     真实网络错误被错误归因
//
// 正确判据必须带明确标记（${ymd} / {ymd} / %Y%m%d / [yyyymmdd] 这一族）。
func TestHasDatePlaceholderOnlyMatchesRealPlaceholders(t *testing.T) {
	// 这些**不是**占位符，必须返回 false
	falseCases := []string{
		"https://example.com/sub?token=abcmmdef",
		"https://api.example.com/s/summary-clash",
		"https://example.com/today.yaml",
		"https://example.com/command/latest",
		"https://sub.example.com/subdays/2026",
		"https://raw.githubusercontent.com/user/repo/main/all.yaml",
		"https://example.com/group/free-a/all.yaml",
	}
	for _, u := range falseCases {
		if hasDatePlaceholder(u) {
			t.Errorf("%s 被误判为含日期占位符（会导致失去重试 + 错误归因）", u)
		}
	}

	// 这些是真实占位符，必须返回 true
	trueCases := []string{
		"https://example.com/${ymd}/sub.yaml",
		"https://example.com/{ymd}/sub.yaml",
		"https://example.com/%Y%m%d/sub.yaml",
		"https://example.com/[yyyymmdd]/sub.yaml",
		"https://example.com/${yyyy}-${mm}-${dd}/sub.yaml",
		"https://example.com/%Y-%m-%d/sub.yaml",
	}
	for _, u := range trueCases {
		if !hasDatePlaceholder(u) {
			t.Errorf("%s 是真实占位符，却未被识别（会丢失「今天/昨天」双候选语义）", u)
		}
	}
}
