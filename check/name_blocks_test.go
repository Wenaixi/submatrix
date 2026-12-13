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

// 角标块必须紧邻国家块才产出内容（2026-12-13 新增规则）。
//
// 背景：角标是 HK² / HK⁰ 这类只含两位国家代码的短标记，单独出现时读者
// 无从知道它指哪个国家。用户把角标拖离国家后，静默跳过比硬拼出
// 一个孤立的 HK² 更符合意图。
func TestCountryTagRequiresAdjacentCountry(t *testing.T) {
	cases := []struct {
		name  string
		blocks []config.NameBlock
		want  string
	}{
		{
			name:  "紧邻国家块时生效",
			blocks: []config.NameBlock{block(config.NameBlockCountry), block(config.NameBlockCountryTag)},
			want:  "🇭🇰 香港|HK²",
		},
		{
			name:  "被别的块隔开时不产出",
			blocks: []config.NameBlock{block(config.NameBlockCountry), block(config.NameBlockSpeed), block(config.NameBlockCountryTag)},
			want:  "🇭🇰 香港|2.5MB/s",
		},
		{
			name:  "排在首位且前面没有国家时不产出",
			blocks: []config.NameBlock{block(config.NameBlockCountryTag), block(config.NameBlockGroupName)},
			want:  "mtf",
		},
		{
			name:  "角标排在国家之前时不产出",
			blocks: []config.NameBlock{block(config.NameBlockCountryTag), block(config.NameBlockCountry)},
			want:  "🇭🇰 香港",
		},
		{
			name:  "只配角标不配国家时整块无效",
			blocks: []config.NameBlock{block(config.NameBlockCountryTag), block(config.NameBlockCustom, "免费A")},
			want:  "免费A",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := nameBlockContext{
				blocks:     tc.blocks,
				separator:  "|",
				groupName:  "mtf",
				country:    "HK",
				countryTag: "HK²",
				speed:      2560,
			}
			// 国家块与角标之间要用空格连接，这里在测试里按实际产出断言：
			// country 段本身是「香港」，两个块之间按 separator 拼。
			got := buildNameFromBlocks(ctx)
			if got != tc.want {
				t.Errorf("期望 %q，实际 %q", tc.want, got)
			}
		})
	}
}

// 角标不得孤立输出：国家块没产出文本时，紧邻的角标也必须失效。
//
// 这是上一轮修复的补漏。原实现只看「上一块是否 country 类型」，
// 而国家块在 res.Country 为空时不产生任何文本，于是右侧角标照常输出，
// 得到不带国旗的 `HK²` —— 与「角标必须紧邻国家才有效」的规则相反。
func TestCountryTagRequiresProducedCountry(t *testing.T) {
	ctx := nameBlockContext{
		blocks: []config.NameBlock{
			block(config.NameBlockCountry),
			block(config.NameBlockCountryTag),
			blockWithText(config.NameBlockCustom, "免费A"),
		},
		separator:  "|",
		groupName:  "mtf",
		country:    "",      // 国家取不到值
		countryTag: "HK²",   // 但角标有值
	}
	got := buildNameFromBlocks(ctx)
	if strings.Contains(got, "HK²") {
		t.Errorf("国家为空时角标不应输出，实际 %q", got)
	}
	if got != "免费A" {
		t.Errorf("期望只剩自定义块 免费A，实际 %q", got)
	}
}
