package config

import "testing"

// C2 回归：组级显式空分隔符不得被 EffectiveSeparator 压成默认 "|"。
func TestResolveGroupSeparatorExplicitEmpty(t *testing.T) {
	empty := ""
	got := ResolveGroup(GroupConfig{Name: "g", Separator: &empty}, Config{Separator: "-"})
	if !got.SeparatorExplicit {
		t.Fatal("显式空分隔符应置 SeparatorExplicit")
	}
	if got.EffectiveSeparator() != "" {
		t.Errorf("显式空应返回空串，实际 %q", got.EffectiveSeparator())
	}
	// 未配组级 + 全局为空 → 默认
	got2 := ResolveGroup(GroupConfig{Name: "g"}, Config{})
	if got2.EffectiveSeparator() != DefaultNameSeparator {
		t.Errorf("未配应取默认 %q，实际 %q", DefaultNameSeparator, got2.EffectiveSeparator())
	}
	// 未配组级 + 全局非空 → 继承全局
	got3 := ResolveGroup(GroupConfig{Name: "g"}, Config{Separator: "-"})
	if got3.EffectiveSeparator() != "-" {
		t.Errorf("应继承全局 -，实际 %q", got3.EffectiveSeparator())
	}
}

// C3 回归：默认预设唯一出处，空预设展示与生效一致。
func TestEffectiveRulePresetDefault(t *testing.T) {
	if EffectiveRulePreset("") != DefaultRulePreset {
		t.Errorf("空预设应回落默认 %q", DefaultRulePreset)
	}
	if EffectiveRulePreset(" PRO_FULL ") != RulePresetProFull {
		t.Errorf("应归一小写去空白，实际 %q", EffectiveRulePreset(" PRO_FULL "))
	}
	got := ResolveGroup(GroupConfig{Name: "g"}, Config{})
	if got.RulePreset != DefaultRulePreset {
		t.Errorf("ResolveGroup 空预设应为默认 %q，实际 %q", DefaultRulePreset, got.RulePreset)
	}
}

// C9 回归：块类型与 isp-mode 枚举校验。
func TestKnownEnums(t *testing.T) {
	for _, ty := range KnownNameBlockTypes() {
		if !IsKnownNameBlockType(ty) {
			t.Errorf("已知块类型 %q 应合法", ty)
		}
	}
	if IsKnownNameBlockType("bogus") {
		t.Error("未知块类型 bogus 应非法")
	}
	if IsKnownNameBlockType("") {
		t.Error("空块类型应非法")
	}
	for _, m := range []string{"auto", "local", "off", " AUTO ", ""} {
		if !IsKnownISPMode(m) {
			t.Errorf("isp-mode %q 应合法", m)
		}
	}
	if IsKnownISPMode("bogus") {
		t.Error("未知 isp-mode 应非法")
	}
}
