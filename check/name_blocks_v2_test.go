package check

import (
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// 任务 2 契约：角标并入国家块、平台厂商块独立输出。
func TestCountryBlockCarriesBadge(t *testing.T) {
	ctx := nameBlockContext{
		separator:  "|",
		country:    "HK",
		countryTag: "HK²",
		groupName:  "g",
		rawName:    "raw-1",
		blocks:     []config.NameBlock{{Type: config.NameBlockCountry}},
	}
	if got := buildNameFromBlocks(ctx); got != "🇭🇰 香港" {
		t.Fatalf("未开角标应只输出国家，实际 %q", got)
	}
	ctx.enhancedTag = true
	if got := buildNameFromBlocks(ctx); got != "🇭🇰 香港²" {
		t.Fatalf("开启角标应输出 🇭🇰 香港²，实际 %q", got)
	}
	ctx.countryTag = "HK⁻¹"
	if got := buildNameFromBlocks(ctx); got != "🇭🇰 香港⁻¹" {
		t.Fatalf("封锁角标应保留上标部分，实际 %q", got)
	}
	ctx.countryTag = "HK¹⁺"
	if got := buildNameFromBlocks(ctx); got != "🇭🇰 香港¹⁺" {
		t.Fatalf("一致角标应保留上标部分，实际 %q", got)
	}
	ctx.countryTag = "HK"
	if got := buildNameFromBlocks(ctx); got != "🇭🇰 香港" {
		t.Fatalf("角标无上标部分时不应输出空尾缀，实际 %q", got)
	}
}

func TestLegacyCountryTagBlockNeverEmitsStandalone(t *testing.T) {
	ctx := nameBlockContext{
		separator:   "|",
		country:     "HK",
		countryTag:  "HK²",
		groupName:   "g",
		enhancedTag: false,
		blocks: []config.NameBlock{
			{Type: config.NameBlockCountry},
			{Type: config.NameBlockCountryTag},
			{Type: config.NameBlockIndex},
		},
	}
	got := buildNameFromBlocks(ctx)
	if strings.Contains(got, "HK²") {
		t.Fatalf("旧 countryTag 块不应再单独产出角标，实际 %q", got)
	}
	if got != "🇭🇰 香港"+config.NameIndexPlaceholder {
		t.Fatalf("旧角标块应被忽略，实际 %q", got)
	}

	// 国家取不到值时，即使 enhancedTag 开着也不能凭空输出角标。
	ctx.country = ""
	ctx.enhancedTag = true
	ctx.blocks = []config.NameBlock{
		{Type: config.NameBlockCountry},
		{Type: config.NameBlockCountryTag},
		{Type: config.NameBlockCustom, Text: "免费A"},
	}
	if got := buildNameFromBlocks(ctx); got != "免费A" {
		t.Fatalf("国家为空时角标不得孤立输出，实际 %q", got)
	}
}

func TestVendorPlatformBlocksEmitOwnTags(t *testing.T) {
	res := &Result{
		Country: "HK",
		Openai:  true,
		Netflix: true,
		X:       true,
		Copilot: true, CopilotAPI: true,
		IPRisk: "0%",
	}
	ctx := nameBlockContext{
		separator:  "|",
		groupName:  "g",
		rawName:    "raw-1",
		country:    "HK",
		countryTag: "HK²",
		res:        res,
		blocks: []config.NameBlock{
			{Type: config.NameBlockRawName},
			{Type: config.PlatformNameBlockType("netflix")},
			{Type: config.PlatformNameBlockType("openai")},
			{Type: config.PlatformNameBlockType("copilot")},
			{Type: config.PlatformNameBlockType("x")},
			{Type: config.PlatformNameBlockType("iprisk")},
		},
	}
	if got, want := buildNameFromBlocks(ctx), "raw-1|NF|GPT⁺|CP|X|0%"; got != want {
		t.Fatalf("厂商块输出 = %q, want %q", got, want)
	}

	// 块顺序决定标签出现的位置，而不是固定按全局平台顺序。
	ctx.blocks = []config.NameBlock{
		{Type: config.PlatformNameBlockType("openai")},
		{Type: config.NameBlockRawName},
		{Type: config.PlatformNameBlockType("netflix")},
	}
	if got, want := buildNameFromBlocks(ctx), "GPT⁺|raw-1|NF"; got != want {
		t.Fatalf("厂商块顺序 = %q, want %q", got, want)
	}

	// 未解锁的厂商块不产出，且不留下空分隔符。
	res.Openai = false
	ctx.blocks = []config.NameBlock{
		{Type: config.NameBlockRawName},
		{Type: config.PlatformNameBlockType("openai")},
		{Type: config.PlatformNameBlockType("netflix")},
	}
	if got, want := buildNameFromBlocks(ctx), "raw-1|NF"; got != want {
		t.Fatalf("未解锁厂商应跳过，实际 %q want %q", got, want)
	}
}

func TestVendorXSuppressedByBadPrefix(t *testing.T) {
	ctx := nameBlockContext{
		separator: "|",
		res:       &Result{Country: "HK", X: true},
		blocks: []config.NameBlock{
			{Type: config.NameBlockCustom, Text: "HK⁻¹"},
			{Type: config.PlatformNameBlockType("x")},
		},
	}
	if got := buildNameFromBlocks(ctx); got != "HK⁻¹" {
		t.Fatalf("前缀含封锁标记时 X 不应输出，实际 %q", got)
	}
}

func TestLegacyPlatformAggregateStillWorks(t *testing.T) {
	res := &Result{Country: "HK", Netflix: true, Openai: true}
	ctx := nameBlockContext{
		separator: "|",
		rawName:   "raw-1",
		res:       res,
		platforms: []string{"netflix", "openai"},
		blocks: []config.NameBlock{
			{Type: config.NameBlockRawName},
			{Type: config.NameBlockPlatform},
		},
	}
	if got, want := buildNameFromBlocks(ctx), "raw-1|NF|GPT⁺"; got != want {
		t.Fatalf("旧聚合块兼容 = %q, want %q", got, want)
	}
	// 平台清单为空时旧聚合块什么都不产出。
	ctx.platforms = nil
	if got, want := buildNameFromBlocks(ctx), "raw-1"; got != want {
		t.Fatalf("平台清单为空时 = %q, want %q", got, want)
	}
}
