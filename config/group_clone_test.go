package config

import "testing"

// R4 回归：ResolveGroup 出口深拷贝——改 res 元素/嵌套 map 后 global/g 不变。
func TestResolveGroupDeepCopy(t *testing.T) {
	sep := "-"
	g := GroupConfig{
		Name: "g1", Separator: &sep,
		URLs:            []string{"https://example.com/a.yaml"},
		FilterProtocols: []string{"http"},
		RuleOverrides: &RuleOverrides{
			Providers: map[string]map[string]any{"custom": {
				"url":     "https://example.com/custom.yaml",
				"headers": map[string]any{"X-Test": []any{"v1"}},
			}},
			Rules: []string{"MATCH,DIRECT"},
		},
	}
	global := Config{
		Platforms:  []string{"openai", "x"},
		NameBlocks: []NameBlock{{Type: NameBlockCountry}},
	}
	res := ResolveGroup(g, global)
	res.URLs[0] = "CHANGED"
	res.FilterProtocols[0] = "CHANGED"
	res.Platforms[0] = "CHANGED"
	res.NameBlocks[0].Type = "CHANGED"
	res.RuleOverrides.Rules[0] = "CHANGED"
	res.RuleOverrides.Providers["custom"]["url"] = "CHANGED"
	// 三层：headers 是 map、其 value 是 []any——改副本最深层不得回污染源。
	res.RuleOverrides.Providers["custom"]["headers"].(map[string]any)["X-Test"].([]any)[0] = "CHANGED"

	if g.URLs[0] == "CHANGED" {
		t.Error("URLs 元素回写到 g")
	}
	if g.FilterProtocols[0] == "CHANGED" {
		t.Error("FilterProtocols 元素回写到 g")
	}
	if global.Platforms[0] == "CHANGED" {
		t.Error("Platforms 元素回写到 global")
	}
	if global.NameBlocks[0].Type == "CHANGED" {
		t.Error("NameBlocks 元素回写到 global")
	}
	if g.RuleOverrides.Rules[0] == "CHANGED" {
		t.Error("RuleOverrides.Rules 元素回写到 g")
	}
	if g.RuleOverrides.Providers["custom"]["url"] == "CHANGED" {
		t.Error("RuleOverrides.Providers 内层 map 回写到 g")
	}
	if got := g.RuleOverrides.Providers["custom"]["headers"].(map[string]any)["X-Test"].([]any)[0]; got == "CHANGED" {
		t.Error("RuleOverrides 三层嵌套（headers 切片）回写到 g")
	}
	// default 组路径（ResolveAllGroups 无组）同样深拷贝。
	glob2 := Config{SubUrls: []string{"https://example.com/a.yaml"}, Platforms: []string{"openai"}}
	all := ResolveAllGroups(glob2)
	if len(all) != 1 {
		t.Fatalf("应有 1 个默认组，实际 %d", len(all))
	}
	all[0].URLs[0] = "CHANGED"
	all[0].Platforms[0] = "CHANGED"
	if glob2.SubUrls[0] == "CHANGED" || glob2.Platforms[0] == "CHANGED" {
		t.Error("default 组出口回写到 global")
	}
}
