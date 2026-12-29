package proxies

import (
	"strings"
	"testing"
)

// TestStripQueryKeepsNonASCIIReadable 锁死「脱敏后的错误文案必须可读」。
//
// 真实缺陷（端到端实测暴露）：urlInErrText 的正则 `https?://[^\s"'<>]+`
// 会把紧跟 URL 的中文一起吞进来——错误文案形如
//   `组 URL 不允许指向本机地址: http://127.0.0.1:1/never.yaml（相对路径请写成 /group/<name>/all.yaml）`
// URL 与中文之间只有空格，正则一口气吃到句尾。随后 stripQuery 用
// u.Redacted() 重建 URL，Go 会对非 ASCII 的 path 做百分号编码，用户在
// 界面上看到的是 `never.yaml%EF%BC%88%E7%9B%B8%E5%AF%B9...` 这种乱码，
// 根本读不出错在哪——而这正是本轮「把失败原因显示给用户」要解决的问题本身。
//
// 判据：输入里没有 query、也没有 userinfo 时，脱敏必须**原样返回**，
// 一个字都不改（该脱敏的才重建）。
//
// 期望行为（先能红的写法）：把 stripQuery 里 `if !hadQuery && !hadUser {
// return raw }` 删掉，本用例即失败——断言里会看到 %EF%BC%88。
func TestStripQueryKeepsNonASCIIReadable(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "URL 后紧跟中文（无 query 无凭据）",
			in:   "http://127.0.0.1:1/never.yaml（相对路径请写成 /group/x/all.yaml）",
			want: "http://127.0.0.1:1/never.yaml（相对路径请写成 /group/x/all.yaml）",
		},
		{
			name: "中文路径本身",
			in:   "https://example.com/订阅/节点.yaml",
			want: "https://example.com/订阅/节点.yaml",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := stripQuery(tc.in)
			if got != tc.want {
				t.Fatalf("脱敏后应保持可读的原样：\n got=%q\nwant=%q", got, tc.want)
			}
			// 百分号编码是最直接的乱码证据，单独断言一次，
			// 免得 future 有人改判据时只比对前缀而漏掉尾部。
			if strings.Contains(got, "%EF%BC%88") || strings.Contains(got, "%E8%AE%A2") {
				t.Fatalf("脱敏结果被百分号编码，用户读到的是乱码：%q", got)
			}
		})
	}
}

// TestStripQueryStillRedacts 反向守住：该脱敏的必须脱敏，
// 不能为了可读性把 query 里的 token 和 userinfo 一起放过。
func TestStripQueryStillRedacts(t *testing.T) {
	cases := []struct{ in, mustNotContain string }{
		{"https://example.com/sub.yaml?token=secret123", "secret123"},
		{"https://user:pass@example.com/sub.yaml", "pass"},
		{"https://tok3n@example.com/sub.yaml", "tok3n"},
	}
	for _, tc := range cases {
		got := stripQuery(tc.in)
		if strings.Contains(got, tc.mustNotContain) {
			t.Errorf("脱敏后仍含 %q：in=%q got=%q", tc.mustNotContain, tc.in, got)
		}
	}
}
