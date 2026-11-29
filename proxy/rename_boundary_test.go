package proxies

import (
	"strings"
	"testing"
)

// 这组测试固化 CountryCodeToFlag 与 Rename 的边界。
//
// 两个真实缺陷的回归：
//  1. 上游 checkip 对 CN 节点返回大洲码 "AS"（亚洲），若当国家码拼国旗，
//     中国节点会挂美属萨摩亚旗 🇦🇸。
//  2. 旧实现用 len(code) != 2 判长度，而 len 数的是字节数——
//     两字节的单字符（如 "é"）会通过检查，随后 []rune(code)[1] 越界 panic。

func TestCountryCodeToFlagRejectsNonASCIIPair(t *testing.T) {
	cases := []struct {
		in   string
		want string
		desc string
	}{
		{"HK", "🇭🇰", "正常两字母"},
		{"hk", "🇭🇰", "小写也应识别"},
		{"US", "🇺🇸", "正常两字母"},
		{"", "🏴‍☠", "空值"},
		{"H", "🏴‍☠", "单字母"},
		{"HKG", "🏴‍☠", "三字母"},
		{"香港", "🏴‍☠", "中文（len 是 6，旧实现已挡住）"},
		{"é", "🏴‍☠", "两字节单字符：旧实现 len=2 会进分支并越界 panic"},
		{"ł", "🏴‍☠", "同上，另一个两字节字符"},
		{"H1", "🏴‍☠", "含数字"},
		{"  ", "🏴‍☠", "空白"},
	}

	for _, c := range cases {
		got := CountryCodeToFlag(c.in)
		if got != c.want {
			t.Errorf("CountryCodeToFlag(%q) = %q，期望 %q（%s）", c.in, got, c.want, c.desc)
		}
	}
}

// 大洲码不能被当作国家码拼国旗。
// 上游 checkip@v0.5.6/pkg/ipinfo/analyze.go:33-34 对 CN 节点返回 ContinentCode，
// 也就是 "AS"（亚洲）。若不拦截，每个中国节点都会显示美属萨摩亚旗。
func TestRenameDoesNotFlagContinentCodes(t *testing.T) {
	ResetRenameCounter()
	defer ResetRenameCounter()

	for _, code := range []string{"AS", "EU", "NA", "AF", "SA", "OC", "AN"} {
		got := Rename(code, "", false)
		// 大洲码应走海盗旗兜底，且标签仍保留原代码
		if !strings.HasPrefix(got, "🏴‍☠") {
			t.Errorf("Rename(%q) = %q，大洲码不应拼国旗（期望海盗旗前缀）", code, got)
		}
		if !strings.Contains(got, code) {
			t.Errorf("Rename(%q) = %q，标签应保留原大洲码", code, got)
		}
	}
}

// 真正的国家码必须正常拼国旗，不能被大洲码规则误伤。
// HK / US / JP 与大洲码不冲突，必须仍然出旗。
func TestRenameStillFlagsRealCountries(t *testing.T) {
	ResetRenameCounter()
	defer ResetRenameCounter()

	cases := []struct{ code, flag string }{
		{"HK", "🇭🇰"},
		{"US", "🇺🇸"},
		{"JP", "🇯🇵"},
		{"TW", "🇹🇼"},
		{"SG", "🇸🇬"},
	}
	for _, c := range cases {
		got := Rename(c.code, "", false)
		if !strings.HasPrefix(got, c.flag) {
			t.Errorf("Rename(%q) = %q，期望以 %s 开头", c.code, got, c.flag)
		}
	}
}

// 大洲码带角标时不应影响角标逻辑：角标本就来自 countryCodeTag。
func TestRenameContinentWithTag(t *testing.T) {
	ResetRenameCounter()
	defer ResetRenameCounter()

	got := Rename("AS", "Local ISP", true)
	if !strings.HasPrefix(got, "🏴‍☠") {
		t.Errorf("Rename(\"AS\", \"Local ISP\", true) = %q，应以海盗旗开头", got)
	}
	if !strings.Contains(got, "Local ISP") {
		t.Errorf("Rename(\"AS\", \"Local ISP\", true) = %q，应包含角标文本", got)
	}
}
