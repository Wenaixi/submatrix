package proxies

import (
	"testing"
)

// 这组测试守护「前端命名预览与后端 Rename 产物格式一致」这一契约。
//
// 前端实现见 frontend/src/views/groups/namingPreviewCore.js。
// 它按同样的规则拼名字，但它跑在浏览器里、断言脚本直接执行它。
// 这里从后端视角把真实产物钉死，两边任何一方改了格式，对照就会露馅。
//
// 【输入契约：country 必须是两字母代码，不是中文国家名】
// res.Country 来自位置查询 API（"HK"/"JP"/"SG"），真实产物形如 🇮🇹IT²_1。
// 注意 CountryCodeToFlag 用 Go 的 len 判长度，中文名的 len 是字节数，
// 所以传中文必然得到海盗旗——这不是 bug，是「输入本就该是代码」的体现。
func TestRenameMatchesFrontendPreviewContract(t *testing.T) {
	// 每条与前端 scripts/check-naming-preview.mjs 的期望值逐字对应。
	cases := []struct {
		desc     string
		country  string
		tag      string
		enhanced bool
		want     string
	}{
		{"带角标", "HK", "HK¹", true, "🇭🇰HK¹_1"},
		{"无角标回退代码+ˣ", "HK", "", true, "🇭🇰HKˣ_1"},
		{"国家与角标皆空", "", "", true, "🏴‍☠_1"},
		{"复合角标", "US", "US¹-US⁰", true, "🇺🇸US¹-US⁰_1"},
		{"非 CF 节点", "IT", "IT²", true, "🇮🇹IT²_1"},
		{"中文名不是合法代码", "香港", "HK¹", true, "🏴‍☠HK¹_1"},
		{"三字母不是合法代码", "USA", "US¹", true, "🏴‍☠US¹_1"},
		{"关闭角标时只留代码", "HK", "HK", false, "🇭🇰HK_1"},
	}
	for _, c := range cases {
		ResetRenameCounter()
		got := Rename(c.country, c.tag, c.enhanced)
		if got != c.want {
			t.Errorf("%s: Rename(%q,%q,%v) = %q，前端预览声称 %q",
				c.desc, c.country, c.tag, c.enhanced, got, c.want)
		}
	}
}
