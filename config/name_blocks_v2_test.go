package config

import (
	"reflect"
	"testing"
)

// 任务 1 契约：平台厂商块、角标并入国家后的归一语义。
func TestPlatformNameBlockTypeRoundTrip(t *testing.T) {
	if got := PlatformNameBlockType("openai"); got != "platform-openai" {
		t.Fatalf("PlatformNameBlockType(openai) = %q, want platform-openai", got)
	}
	if v, ok := NameBlockPlatformVendor("platform-openai"); !ok || v != "openai" {
		t.Fatalf("NameBlockPlatformVendor(platform-openai) = %q,%v", v, ok)
	}
	if _, ok := NameBlockPlatformVendor(NameBlockPlatform); ok {
		t.Error("旧聚合块 platform 不应被当作厂商块")
	}
	if _, ok := NameBlockPlatformVendor("platform-unknown"); ok {
		t.Error("未知厂商不应被接受")
	}
	if !IsKnownNameBlockType(PlatformNameBlockType("netflix")) {
		t.Error("platform-netflix 应是合法块类型")
	}
	if IsKnownNameBlockType("platform-unknown") {
		t.Error("platform-unknown 不应是合法块类型")
	}
	for _, p := range KnownPlatforms() {
		if !IsKnownNameBlockType(PlatformNameBlockType(p)) {
			t.Errorf("KnownPlatforms 元素 %q 的厂商块类型未登记", p)
		}
	}
}

func TestNormalizeNameBlocksSemantics(t *testing.T) {
	in := []NameBlock{
		{Type: NameBlockCountry},
		{Type: NameBlockCountryTag},
		{Type: PlatformNameBlockType("netflix")},
		{Type: NameBlockPlatform},
		{Type: PlatformNameBlockType("openai")},
		{Type: PlatformNameBlockType("netflix")},
		{Type: NameBlockCustom, Text: "免费A"},
		{Type: "unknown-type"},
	}
	out, vendors, legacy := NormalizeNameBlocks(in)
	if !legacy {
		t.Error("出现 countryTag 时 legacyCountryTag 应为 true")
	}
	wantVendors := []string{"netflix", "openai"}
	if !reflect.DeepEqual(vendors, wantVendors) {
		t.Errorf("vendors = %v, want %v", vendors, wantVendors)
	}
	wantTypes := []string{NameBlockCountry, PlatformNameBlockType("netflix"), PlatformNameBlockType("openai"), NameBlockCustom}
	var gotTypes []string
	for _, b := range out {
		gotTypes = append(gotTypes, b.Type)
	}
	if !reflect.DeepEqual(gotTypes, wantTypes) {
		t.Errorf("out types = %v, want %v", gotTypes, wantTypes)
	}
	if out[len(out)-1].Text != "免费A" {
		t.Errorf("custom 文本应保留，实际 %q", out[len(out)-1].Text)
	}

	// nil 保持 nil；显式空切片保持非 nil 空切片（三态不能被抹平）。
	if out, vendors, legacy := NormalizeNameBlocks(nil); out != nil || vendors != nil || legacy {
		t.Errorf("nil 输入应原样返回 nil，实际 out=%v vendors=%v legacy=%v", out, vendors, legacy)
	}
	empty := []NameBlock{}
	out, _, _ = NormalizeNameBlocks(empty)
	if out == nil || len(out) != 0 {
		t.Errorf("显式空切片应保持非 nil 空，实际 %#v", out)
	}

	// 只有旧聚合块时保留聚合并返回空厂商列表。
	out, vendors, legacy = NormalizeNameBlocks([]NameBlock{{Type: NameBlockPlatform}})
	if len(out) != 1 || out[0].Type != NameBlockPlatform || len(vendors) != 0 || legacy {
		t.Errorf("旧聚合块应原样保留，实际 out=%+v vendors=%v legacy=%v", out, vendors, legacy)
	}
}

func TestResolveGroupNameBlocksV2(t *testing.T) {
	global := Config{
		Platforms:  []string{"iprisk", "openai", "gemini", "youtube"},
		NameBlocks: []NameBlock{{Type: NameBlockPlatform}},
	}

	// 只有旧聚合块：继续使用全局 platforms。
	got := ResolveGroup(GroupConfig{Name: "g"}, global)
	if !reflect.DeepEqual(got.Platforms, global.Platforms) {
		t.Errorf("旧聚合块的 Platforms = %v, want %v", got.Platforms, global.Platforms)
	}

	// 组级厂商块：Platforms 跟随块顺序与去重，旧聚合块被移除。
	gBlocks := []NameBlock{
		{Type: NameBlockCountry},
		{Type: PlatformNameBlockType("netflix")},
		{Type: NameBlockPlatform},
		{Type: PlatformNameBlockType("openai")},
	}
	got = ResolveGroup(GroupConfig{Name: "g", NameBlocks: gBlocks}, global)
	if want := []string{"netflix", "openai"}; !reflect.DeepEqual(got.Platforms, want) {
		t.Errorf("厂商块的 Platforms = %v, want %v", got.Platforms, want)
	}
	if eff := got.EffectiveNameBlocks(); len(eff) != 3 || eff[1].Type != PlatformNameBlockType("netflix") || eff[2].Type != PlatformNameBlockType("openai") {
		t.Errorf("厂商块归一结果不符，实际 %+v", eff)
	}

	// 旧 countryTag 块：置 EnhancedTag 并移除该块（不再独立成段）。
	got = ResolveGroup(GroupConfig{Name: "g", NameBlocks: []NameBlock{
		{Type: NameBlockCountry}, {Type: NameBlockCountryTag}, {Type: NameBlockIndex},
	}}, Config{})
	if !got.EnhancedTag {
		t.Error("出现 countryTag 块时应启用 EnhancedTag")
	}
	eff := got.EffectiveNameBlocks()
	if len(eff) != 2 || eff[0].Type != NameBlockCountry || eff[1].Type != NameBlockIndex {
		t.Errorf("countryTag 应被移除，实际 %+v", eff)
	}

	// 全局块里的 countryTag 同样归一。
	got = ResolveGroup(GroupConfig{Name: "g"}, Config{NameBlocks: []NameBlock{
		{Type: NameBlockCountry}, {Type: NameBlockCountryTag},
	}})
	if !got.EnhancedTag {
		t.Error("全局 countryTag 块应启用组的 EnhancedTag")
	}
	if len(got.EffectiveNameBlocks()) != 1 {
		t.Errorf("全局 countryTag 应被移除，实际 %+v", got.EffectiveNameBlocks())
	}

	// 显式空块：保持 legacy 分支，Platforms 仍走全局。
	empty := []NameBlock{}
	got = ResolveGroup(GroupConfig{Name: "g", NameBlocks: empty}, global)
	if got.EffectiveNameBlocks() != nil {
		t.Errorf("显式空块应让 EffectiveNameBlocks 返回 nil，实际 %+v", got.EffectiveNameBlocks())
	}
	if !reflect.DeepEqual(got.Platforms, global.Platforms) {
		t.Errorf("显式空块的 Platforms = %v, want %v", got.Platforms, global.Platforms)
	}
}

func TestOriginDefaultNameBlocksV2(t *testing.T) {
	want := []string{
		NameBlockCountry, NameBlockIndex, NameBlockSpeed,
		NameBlockPlatform, NameBlockISP, NameBlockCustom,
	}
	eff := ResolveGroup(GroupConfig{Name: "g"}, *OriginDefaultConfig).EffectiveNameBlocks()
	var got []string
	for _, b := range eff {
		got = append(got, b.Type)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("默认块 = %v, want %v", got, want)
	}
}

// ResolveAllGroups 的无 groups 兼容分支也要做同样的块归一。
func TestResolveAllGroupsDefaultBranchNormalizesBlocks(t *testing.T) {
	got := ResolveAllGroups(Config{
		NameBlocks: []NameBlock{
			{Type: NameBlockCountry}, {Type: NameBlockCountryTag},
			{Type: PlatformNameBlockType("netflix")},
		},
		Platforms: []string{"openai"},
	})
	if len(got) != 1 {
		t.Fatalf("默认组数量 = %d", len(got))
	}
	if !got[0].EnhancedTag {
		t.Error("countryTag 块应启用 EnhancedTag")
	}
	if want := []string{"netflix"}; !reflect.DeepEqual(got[0].Platforms, want) {
		t.Errorf("Platforms = %v, want %v", got[0].Platforms, want)
	}
	if eff := got[0].EffectiveNameBlocks(); len(eff) != 2 || eff[0].Type != NameBlockCountry || eff[1].Type != PlatformNameBlockType("netflix") {
		t.Errorf("默认分支块归一不符，实际 %+v", eff)
	}
}

// 显式块列表非空但既没有厂商块也没有旧聚合 platform 块时，块模式不再检测任何平台
// （与前端「当前没有平台厂商块：本轮不会检测任何平台」提示一致）。
// 只有显式空块（legacy 分支）或仍保留旧聚合块时，才沿用全局 platforms。
func TestExplicitBlocksWithoutPlatformDisableDetection(t *testing.T) {
	global := Config{Platforms: []string{"openai", "netflix"}}
	got := ResolveGroup(GroupConfig{
		Name: "g",
		NameBlocks: []NameBlock{
			{Type: NameBlockCountry},
			{Type: NameBlockCustom, Text: "免费A"},
		},
	}, global)
	if len(got.Platforms) != 0 {
		t.Fatalf("无平台块的显式块列表不应继承全局平台检测，Platforms=%v", got.Platforms)
	}
	// 仍有旧聚合块：保留全局检测清单。
	got = ResolveGroup(GroupConfig{
		Name:       "g2",
		NameBlocks: []NameBlock{{Type: NameBlockCountry}, {Type: NameBlockPlatform}},
	}, global)
	if !reflect.DeepEqual(got.Platforms, global.Platforms) {
		t.Fatalf("保留旧聚合块时应沿用全局 platforms，实际 %v", got.Platforms)
	}
}
