package check

// 本文件锁定「命名块系统」与「ISP 类型判定」两个分支合并后的衔接行为
// （2026-12-13）。
//
// 为什么需要独立的集成测试：两个分支当初是并行开发的，各自都有充分测试，
// 但没有人验证过「块模式 + ISP 四分类」同时生效时的最终名字。
// 合并时最容易漏的正是这种跨模块接口 —— 单侧全绿而组合起来不成立。

import (
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// nameBlockISPContext 构造一个块模式、且 ISP 标签已知的命名上下文。
func nameBlockISPContext(ispTag string, blocks []config.NameBlock) nameBlockContext {
	return nameBlockContext{
		blocks:    blocks,
		separator: "|",
		groupName: "mtf",
		country:   "HK",
		countryTag: "HK²",
		ispTag:    ispTag,
	}
}

func ispBlockT(t string) config.NameBlock {
	return config.NameBlock{Type: t}
}

func blockWithText(t string, text string) config.NameBlock {
	return config.NameBlock{Type: t, Text: text}
}

// TestISPBlockEmitsFlClashClassification 锁定 ISP 块输出的是 FlClash 四分类中文值。
//
// 此前 ISP 检测需要四个付费 API key，实际从未生效；改造后本地/在线零密钥即可
// 判出四类。若哪天有人把这个值改回空串或英文枚举，名字里就会丢掉这一块，
// 而用户只会觉得「检测没生效」—— 所以在这里钉住。
func TestISPBlockEmitsFlClashClassification(t *testing.T) {
	cases := []string{"住宅", "移动网络", "商业", "机房"}
	for _, isp := range cases {
		t.Run(isp, func(t *testing.T) {
			ctx := nameBlockISPContext(isp, []config.NameBlock{
				ispBlockT(config.NameBlockCountryTag),
				ispBlockT(config.NameBlockISP),
			})
			got := buildNameFromBlocks(ctx)
			if !strings.Contains(got, isp) {
				t.Errorf("名字应含 ISP 分类 %q，实际 %q", isp, got)
			}
		})
	}
}

// TestISPBlockOmittedWhenEmpty 锁定「没有 ISP 数据时不留空段」。
//
// 这是块模型与旧路径的关键差异：旧路径是无脑 append，没有数据就不加；
// 块模型必须先判空再拼，否则会产出 `HK²||免费A` 这种双竖线。
func TestISPBlockOmittedWhenEmpty(t *testing.T) {
	// 角标必须紧邻国家块才产出，所以这里带上国家块 —— 否则角标本身
	// 就会被新规则跳过，测不到「ISP 空值不留空段」这个真正目标。
	ctx := nameBlockISPContext("", []config.NameBlock{
			ispBlockT(config.NameBlockCountry),
			ispBlockT(config.NameBlockCountryTag),
			ispBlockT(config.NameBlockISP),
			blockWithText(config.NameBlockCustom, "免费A"),
		})
	got := buildNameFromBlocks(ctx)
	if strings.Contains(got, "||") {
		t.Errorf("ISP 为空时不应留下连续分隔符，实际 %q", got)
	}
	if got != "🇭🇰 香港|HK²|免费A" {
		t.Errorf("期望 🇭🇰 香港|HK²|免费A，实际 %q", got)
	}
}

// TestISPBlockPositionFollowsConfig 锁定 ISP 块的位置由配置顺序决定，
// 而不是像旧路径那样永远排在最后一位。
func TestISPBlockPositionFollowsConfig(t *testing.T) {
	// ISP 放最前
	ctx := nameBlockISPContext("机房", []config.NameBlock{
		ispBlockT(config.NameBlockISP),
		ispBlockT(config.NameBlockCountryTag),
		blockWithText(config.NameBlockCustom, "免费A"),
	})
	got := buildNameFromBlocks(ctx)
	if !strings.HasPrefix(got, "机房") {
		t.Errorf("ISP 块配置在首位时应出现在名字开头，实际 %q", got)
	}

	// ISP 放最后（旧路径的固定位置）
	ctx2 := nameBlockISPContext("机房", []config.NameBlock{
		ispBlockT(config.NameBlockCountryTag),
		blockWithText(config.NameBlockCustom, "免费A"),
		ispBlockT(config.NameBlockISP),
	})
	got2 := buildNameFromBlocks(ctx2)
	if !strings.HasSuffix(got2, "机房") {
		t.Errorf("ISP 块配置在末位时应出现在名字结尾，实际 %q", got2)
	}
}
