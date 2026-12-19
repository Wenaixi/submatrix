package check

import (
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// 本文件固化「节点名块列表」的四条核心规则：
//   1. 块顺序决定名字形态
//   2. index 块的位置就是序号的位置（占位符语义）
//   3. 取不到值的块自动跳过，不产生连续分隔符
//   4. custom 块的文本原样插入

func block(t string, text ...string) config.NameBlock {
	b := config.NameBlock{Type: t}
	if len(text) > 0 {
		b.Text = text[0]
	}
	return b
}

// 块顺序决定名字形态：默认顺序 country → countryTag → index → speed → platform → isp → custom
func TestNameBlocksOrderDeterminesShape(t *testing.T) {
	ctx := nameBlockContext{
		separator:  "|",
		country:    "HK",
		countryTag: "HK²",
		groupName:  "mtf",
		rawName:    "HK-hy2-01",
		speed:      2560,
		ispTag:     "家宽",
		res:        &Result{Country: "HK", Netflix: true},
		platforms:  []string{"netflix"},
	}

	// 顺序一：序号紧贴组名之后，自定义在后
	ctx.blocks = []config.NameBlock{
		block(config.NameBlockGroupName), block(config.NameBlockIndex),
		block(config.NameBlockCustom, "免费A"),
	}
	if got := buildNameFromBlocks(ctx); got != "mtf"+config.NameIndexPlaceholder+"|免费A" {
		t.Errorf("组名→序号→自定义 应得 mtf[序号]|免费A，实际 %q", got)
	}

	// 顺序二：序号排在最后，自定义在前——槽位必须跟着块走，而不是固定在末尾
	ctx.blocks = []config.NameBlock{
		block(config.NameBlockCustom, "免费A"), block(config.NameBlockGroupName),
		block(config.NameBlockIndex),
	}
	if got := buildNameFromBlocks(ctx); got != "免费A|mtf"+config.NameIndexPlaceholder {
		t.Errorf("自定义→组名→序号 应得 免费A|mtf[序号]，实际 %q", got)
	}

	// 顺序三：不给 index 块就不产生占位符，名字形态完全由用户决定
	ctx.blocks = []config.NameBlock{
		block(config.NameBlockCountry), block(config.NameBlockRawName),
	}
	if got := buildNameFromBlocks(ctx); got != "🇭🇰 香港|HK-hy2-01" {
		t.Errorf("国家→原名 应得 🇭🇰 香港|HK-hy2-01，实际 %q", got)
	}
	if strings.Contains(buildNameFromBlocks(ctx), config.NameIndexPlaceholder) {
		t.Error("没有 index 块时不应产生占位符")
	}
}

// index 位置正确：占位符必须落在 index 块所在的位置
func TestNameBlockIndexPlacement(t *testing.T) {
	ctx := nameBlockContext{
		separator: "|",
		groupName: "mtf",
		blocks: []config.NameBlock{
			block(config.NameBlockGroupName), block(config.NameBlockIndex),
			block(config.NameBlockCustom, "免费A"),
		},
	}
	got := buildNameFromBlocks(ctx)

	want := "mtf" + config.NameIndexPlaceholder + "|免费A"
	if got != want {
		t.Fatalf("占位符位置错误：期望 %q，实际 %q", want, got)
	}
	// 占位符必须紧跟在组名之后、自定义之前，而不是出现在末尾
	idx := strings.Index(got, config.NameIndexPlaceholder)
	if idx < len("mtf") {
		t.Errorf("占位符不应出现在组名之前，实际位置 %d", idx)
	}
	if strings.HasSuffix(got, config.NameIndexPlaceholder) {
		t.Error("占位符不应被追加到名字末尾——那正是旧实现 mtf|免费A-1 的错法")
	}
}

// 空块自动跳过：取不到值的块不能留下 `||` 这种连续分隔符
func TestNameBlocksSkipEmpty(t *testing.T) {
	ctx := nameBlockContext{
		separator: "|",
		groupName: "mtf",
		// country / countryTag / speed / ispTag 全为空
		blocks: []config.NameBlock{
			block(config.NameBlockCountry),
			block(config.NameBlockCountryTag),
			block(config.NameBlockGroupName),
			block(config.NameBlockSpeed),
			block(config.NameBlockISP),
			block(config.NameBlockCustom, "   "), // 只有空白也算空
		},
	}
	got := buildNameFromBlocks(ctx)
	if got != "mtf" {
		t.Errorf("全部空块应只剩组名 mtf，实际 %q", got)
	}
	if strings.Contains(got, "||") {
		t.Errorf("不应产生连续分隔符，实际 %q", got)
	}
}

// custom 块文本原样插入（首尾空白会去掉，内部原样保留）
func TestNameBlockCustomText(t *testing.T) {
	ctx := nameBlockContext{separator: "|", groupName: "mtf"}
	ctx.blocks = []config.NameBlock{
		block(config.NameBlockCustom, "  免费 A  "),
		block(config.NameBlockGroupName),
	}
	if got := buildNameFromBlocks(ctx); got != "免费 A|mtf" {
		t.Errorf("custom 文本应原样插入，实际 %q", got)
	}

	// 自定义分隔符也要生效
	ctx.separator = "-"
	if got := buildNameFromBlocks(ctx); got != "免费 A-mtf" {
		t.Errorf("自定义分隔符未生效，实际 %q", got)
	}
}

// 未登记中文名的国家回退成代码本身，但国旗仍然正确（ZZ 是合法两字母码）
func TestNameBlockCountryFallback(t *testing.T) {
	ctx := nameBlockContext{
		separator: "|",
		country:   "ZZ",
		blocks:    []config.NameBlock{block(config.NameBlockCountry)},
	}
	if got := buildNameFromBlocks(ctx); got != "🇿🇿 ZZ" {
		t.Errorf("未登记国家应回退成代码 + 国旗，实际 %q", got)
	}

	// 非两字母码（非法输入）走海盗旗，与 CountryCodeToFlag 一致
	ctx.country = "火星"
	if got := buildNameFromBlocks(ctx); got != "🏴‍☠ 火星" {
		t.Errorf("非法国家码应是海盗旗 + 原值，实际 %q", got)
	}
}

// 块列表为空时必须回退旧命名逻辑（这是迁移期的兼容保证）
func TestNameBlocksEmptyFallsBack(t *testing.T) {
	grp := config.ResolvedGroupConfig{Name: "mtf"}
	if grp.EffectiveNameBlocks() != nil {
		t.Error("空块列表应返回 nil，让调用方回退旧命名规则")
	}

	// 未知类型被过滤掉，避免在拼装层产生无法解释的空段
	grp.NameBlocks = []config.NameBlock{block("unknown"), block(config.NameBlockGroupName)}
	blocks := grp.EffectiveNameBlocks()
	if len(blocks) != 1 || blocks[0].Type != config.NameBlockGroupName {
		t.Errorf("未知块类型应被过滤，实际 %+v", blocks)
	}
}

// 角标合并到国家块后，旧 countryTag 块被直接忽略，不再单独成段。
func TestLegacyCountryTagBlockIgnoredInBlockMode(t *testing.T) {
	ctx := nameBlockContext{
		separator:  "|",
		groupName:  "mtf",
		country:    "HK",
		countryTag: "HK²",
		blocks: []config.NameBlock{
			block(config.NameBlockCountry),
			block(config.NameBlockCountryTag),
			block(config.NameBlockCustom, "免费A"),
		},
	}
	if got, want := buildNameFromBlocks(ctx), "🇭🇰 香港|免费A"; got != want {
		t.Fatalf("旧角标块应被忽略 = %q, want %q", got, want)
	}
	ctx.enhancedTag = true
	if got, want := buildNameFromBlocks(ctx), "🇭🇰 香港²|免费A"; got != want {
		t.Fatalf("开启角标应作用到国家块 = %q, want %q", got, want)
	}
	// 国家为空时角标不得孤立输出，也不得留下连续分隔符。
	ctx.country = ""
	if got, want := buildNameFromBlocks(ctx), "免费A"; got != want {
		t.Fatalf("国家为空时角标不应输出 = %q, want %q", got, want)
	}
}
