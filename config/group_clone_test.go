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
		// 保留旧聚合 platform 块：块模式无任何平台块时 Platforms 会按语义清空，
		// 本测试要覆盖的是「继承来的 Platforms 切片出口必须深拷贝」。
		NameBlocks: []NameBlock{{Type: NameBlockCountry}, {Type: NameBlockPlatform}},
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

// R3-5/7 回归：RuleOverrides 里的强类型容器（[]string/map[string]string/
// map[string][]string）也要深拷贝；CloneResolved 的显式空切片保持非 nil len 0。
func TestCloneRuleOverridesTypedContainersAndEmptySlices(t *testing.T) {
	g := GroupConfig{
		Name:            "g1",
		URLs:            []string{},
		FilterProtocols: []string{},
		NameBlocks:      []NameBlock{},
		RuleOverrides: &RuleOverrides{
			Providers: map[string]map[string]any{
				"p1": {
					"headers": map[string]string{"X-Test": "v1"},
					"list":    []string{"a", "b"},
					"nested":  map[string][]string{"k": {"x"}},
				},
			},
		},
	}
	global := Config{Platforms: []string{}}
	res := ResolveGroup(g, global)

	p := res.RuleOverrides.Providers["p1"]
	p["headers"].(map[string]string)["X-Test"] = "CHANGED"
	p["list"].([]string)[0] = "CHANGED"
	p["nested"].(map[string][]string)["k"][0] = "CHANGED"

	if got := g.RuleOverrides.Providers["p1"]["headers"].(map[string]string)["X-Test"]; got == "CHANGED" {
		t.Error("map[string]string 嵌套回写到源配置")
	}
	if got := g.RuleOverrides.Providers["p1"]["list"].([]string)[0]; got == "CHANGED" {
		t.Error("[]string 嵌套回写到源配置")
	}
	if got := g.RuleOverrides.Providers["p1"]["nested"].(map[string][]string)["k"][0]; got == "CHANGED" {
		t.Error("map[string][]string 嵌套回写到源配置")
	}

	// 显式空切片经 CloneResolved 后仍为非 nil 且 len=0。
	if res.URLs == nil || len(res.URLs) != 0 {
		t.Errorf("URLs 显式空切片应保持非 nil len 0，得到 %#v", res.URLs)
	}
	if res.FilterProtocols == nil || len(res.FilterProtocols) != 0 {
		t.Errorf("FilterProtocols 显式空切片应保持非 nil len 0，得到 %#v", res.FilterProtocols)
	}
	if res.Platforms == nil || len(res.Platforms) != 0 {
		t.Errorf("Platforms 显式空切片应保持非 nil len 0，得到 %#v", res.Platforms)
	}
	if res.NameBlocks == nil || len(res.NameBlocks) != 0 {
		t.Errorf("NameBlocks 显式空切片应保持非 nil len 0，得到 %#v", res.NameBlocks)
	}
}

// cloneAnyValue 保留 typed nil 与非 nil 空容器的区别。
func TestCloneAnyValuePreservesNilVsEmpty(t *testing.T) {
	src := map[string]any{
		"empty":    []string{},
		"nilSlice": []string(nil),
		"emptyMap": map[string]string{},
		"nilMap":   map[string]string(nil),
	}
	cloned := cloneAnyValue(src).(map[string]any)
	if cloned["empty"].([]string) == nil {
		t.Error("非 nil 空切片应保持非 nil")
	}
	if cloned["nilSlice"].([]string) != nil {
		t.Error("nil 切片应保持 nil")
	}
	if cloned["emptyMap"].(map[string]string) == nil {
		t.Error("非 nil 空 map 应保持非 nil")
	}
	if cloned["nilMap"].(map[string]string) != nil {
		t.Error("nil map 应保持 nil")
	}
}
