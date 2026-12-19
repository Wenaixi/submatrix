package check

import (
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/proxy"
)

// R6：海盗旗生产侧/消费侧码点必须同形。
// 生产侧（proxies.CountryCodeToFlag）不带 VS16，消费侧曾按带 VS16 的串 contains，
// 导致 X 标签抑制永不命中。
func TestPirateFlagSuppressesXTag(t *testing.T) {
	res := &Result{X: true}
	for _, base := range []string{
		proxies.PirateFlag,
		proxies.PirateFlag + "\uFE0F", // 外部输入带 VS16 的形态
		"🏴‍☠️ 火星",
	} {
		if tags := platformTagsFor([]string{"x"}, res, base); len(tags) != 0 {
			t.Errorf("base=%q 应抑制 X 标签，得到 %v", base, tags)
		}
	}
	// 反向：没有封锁标记时必须正常产出 X，证明抑制不是恒真。
	if tags := platformTagsFor([]string{"x"}, res, "HK¹"); len(tags) != 1 || tags[0] != "X" {
		t.Errorf("无封锁标记时应产出 X，得到 %v", tags)
	}
}

// R6：单一常量必须与 rename 的生产字面量一致，且不含 VS16。
func TestPirateFlagConstantMatchesRename(t *testing.T) {
	if proxies.PirateFlag != proxies.CountryCodeToFlag("") {
		t.Fatalf("常量 %q 与 rename 生产字面量 %q 不一致", proxies.PirateFlag, proxies.CountryCodeToFlag(""))
	}
	if strings.Contains(proxies.PirateFlag, "\uFE0F") {
		t.Fatalf("常量不得含 VS16: %q", proxies.PirateFlag)
	}
	if !proxies.ContainsPirateFlag("🏴‍☠️") || proxies.ContainsPirateFlag("HK¹") {
		t.Fatal("ContainsPirateFlag 必须兼容带 VS16 的输入且不误命中普通角标")
	}
}
