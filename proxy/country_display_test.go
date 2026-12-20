package proxies

import "testing"

// 本文件守护「后端 country 块与前端预览产物一致」这一契约。
//
// 前端实现见 frontend/src/views/groups/namingPreviewCore.js 的 countryDisplay，
// 它有一份同样的中文地区名表。两边任何一方改了对照表，这里就会露馅。
//
// 前端断言脚本 frontend/scripts/check-naming-preview.mjs 的期望值与这里逐字对应。
func TestCountryDisplayMatchesFrontendPreview(t *testing.T) {
	cases := []struct {
		code string
		want string
	}{
		{"HK", "🇭🇰 香港"},
		{"JP", "🇯🇵 日本"},
		{"US", "🇺🇸 美国"},
		{"SG", "🇸🇬 新加坡"},
		{"TW", "🇹🇼 台湾"},
		{"GB", "🇬🇧 英国"},
		// 未登记中文名 → 回退成代码本身，但国旗仍然正确
		{"ZZ", "🇿🇿 ZZ"},
		// 非两字母码 → 海盗旗
		{"USA", "🏴‍☠ USA"},
		// 大洲码 → 海盗旗（与 isContinentCode 一致），名字也必须是代码本身：
		// SA 既是南美洲也是沙特，查中文名表会拼出「🏴‍☠ 沙特」这种自相矛盾的产物。
		{"AS", "🏴‍☠ AS"},
		{"SA", "🏴‍☠ SA"},
		{"EU", "🏴‍☠ EU"},
		// 空输入不产出
		{"", ""},
	}
	for _, c := range cases {
		if got := CountryDisplay(c.code); got != c.want {
			t.Errorf("CountryDisplay(%q) = %q，前端预览声称 %q", c.code, got, c.want)
		}
	}
}

// country 块产物不能带计数器：那个职责已经交给 index 块。
func TestCountryDisplayHasNoCounter(t *testing.T) {
	// 连续调用两次必须是同一结果（旧 Rename 会自增 _1/_2）
	if a, b := CountryDisplay("HK"), CountryDisplay("HK"); a != b {
		t.Errorf("country 块不应有计数器副作用：%q != %q", a, b)
	}
}
