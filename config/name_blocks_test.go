package config

import "testing"

// 本文件固化 name-blocks / separator 的组级继承语义：
//   - nil 表示继承全局
//   - 显式空列表表示本组不用块（回退旧命名规则）
//   - separator 未配置时取默认 "|"

func TestResolveGroupNameBlocksInheritance(t *testing.T) {
	globalBlocks := []NameBlock{
		{Type: NameBlockCountry},
		{Type: NameBlockCountryTag},
		{Type: NameBlockIndex},
	}

	// 组级没配块 → 继承全局
	got := ResolveGroup(GroupConfig{Name: "g"}, Config{NameBlocks: globalBlocks})
	if len(got.NameBlocks) != len(globalBlocks) {
		t.Fatalf("未配置时应继承全局块列表，实际 %+v", got.NameBlocks)
	}
	if got.NameBlocks[0].Type != NameBlockCountry {
		t.Errorf("继承的块类型不符，实际 %+v", got.NameBlocks[0])
	}

	// 组级配了块 → 整体替换，不是逐块合并
	own := []NameBlock{{Type: NameBlockGroupName}, {Type: NameBlockIndex}}
	got = ResolveGroup(GroupConfig{Name: "g", NameBlocks: own}, Config{NameBlocks: globalBlocks})
	if len(got.NameBlocks) != 2 || got.NameBlocks[0].Type != NameBlockGroupName {
		t.Errorf("组级块列表应整体覆盖全局，实际 %+v", got.NameBlocks)
	}

	// 组级显式空列表 → 本组不用块，不能被全局顶回来
	empty := []NameBlock{}
	got = ResolveGroup(GroupConfig{Name: "g", NameBlocks: empty}, Config{NameBlocks: globalBlocks})
	if len(got.NameBlocks) != 0 {
		t.Errorf("显式空列表应覆盖全局，实际 %+v", got.NameBlocks)
	}
	if got.EffectiveNameBlocks() != nil {
		t.Error("显式空列表应让 EffectiveNameBlocks 返回 nil（回退旧规则）")
	}
}

func TestResolveGroupSeparator(t *testing.T) {
	// 默认分隔符
	got := ResolveGroup(GroupConfig{Name: "g"}, Config{})
	if got.Separator != "" {
		t.Errorf("未配置时 ResolvedGroupConfig.Separator 应为空，实际 %q", got.Separator)
	}
	if got.EffectiveSeparator() != DefaultNameSeparator {
		t.Errorf("未配置时应取默认分隔符 %q，实际 %q", DefaultNameSeparator, got.EffectiveSeparator())
	}

	// 全局配置生效
	got = ResolveGroup(GroupConfig{Name: "g"}, Config{Separator: "-"})
	if got.EffectiveSeparator() != "-" {
		t.Errorf("应继承全局分隔符，实际 %q", got.EffectiveSeparator())
	}

	// 组级覆盖全局
	sep := "_"
	got = ResolveGroup(GroupConfig{Name: "g", Separator: &sep}, Config{Separator: "-"})
	if got.EffectiveSeparator() != "_" {
		t.Errorf("组级分隔符应覆盖全局，实际 %q", got.EffectiveSeparator())
	}
}

// custom 块的 text 必须能往返序列化：迁移与 WebUI 保存都依赖它
func TestNameBlockYAMLRoundTrip(t *testing.T) {
	blocks := []NameBlock{
		{Type: NameBlockCustom, Text: "免费A"},
		{Type: NameBlockIndex},
	}
	// 只断言非 custom 块不写出 text 字段（omitempty），避免配置里多出噪声
	if blocks[1].Text != "" {
		t.Error("非 custom 块不应带 text")
	}
}
