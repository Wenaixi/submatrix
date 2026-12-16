package app

import (
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
	"github.com/goccy/go-yaml"
)

// TestMarshalGroupsBlockPreservesNameBlocksTriState 钉住 NEW-1：未配（nil）组经保存落盘
// 不得被洗成显式空；显式空与自定义原样保留。重载断言 nil/默认七块与显式空的差异。
func TestMarshalGroupsBlockPreservesNameBlocksTriState(t *testing.T) {
	groups := []config.GroupConfig{
		{Name: "nilg", URLs: []string{"https://a.example/x.yaml"}},
		{Name: "emptyg", URLs: []string{"https://a.example/x.yaml"}, NameBlocks: []config.NameBlock{}},
		{Name: "cust", URLs: []string{"https://a.example/x.yaml"}, NameBlocks: []config.NameBlock{{Type: config.NameBlockCountry}}},
	}
	block, err := marshalGroupsBlock(groups)
	if err != nil {
		t.Fatalf("marshalGroupsBlock: %v", err)
	}
	if strings.Count(block, "name-blocks:") != 2 {
		t.Fatalf("仅显式空与自定义组应写 name-blocks 键（2 处），实际块:\n%s", block)
	}
	var probe struct {
		Groups []config.GroupConfig `yaml:"groups"`
	}
	if err := yaml.Unmarshal([]byte(block), &probe); err != nil {
		t.Fatalf("块无法解析: %v\n%s", err, block)
	}
	if len(probe.Groups) != 3 {
		t.Fatalf("往返组数=%d want 3", len(probe.Groups))
	}
	// 未配：重载仍为 nil，Resolve 后继承默认七块
	if probe.Groups[0].NameBlocks != nil {
		t.Errorf("未配组重载后应为 nil，实际 %#v\n%s", probe.Groups[0].NameBlocks, block)
	}
	if eff := config.ResolveGroup(probe.Groups[0], *config.OriginDefaultConfig).EffectiveNameBlocks(); len(eff) != 7 {
		t.Errorf("未配组应继承默认七块，实际 len=%d %+v", len(eff), eff)
	}
	// 显式空：重载仍为非 nil 空，覆盖默认走旧规则
	if probe.Groups[1].NameBlocks == nil || len(probe.Groups[1].NameBlocks) != 0 {
		t.Errorf("显式空组重载后应为非 nil 空切片，实际 %#v", probe.Groups[1].NameBlocks)
	}
	if got := config.ResolveGroup(probe.Groups[1], *config.OriginDefaultConfig); got.EffectiveNameBlocks() != nil {
		t.Errorf("显式空组 EffectiveNameBlocks 应为 nil，实际 %+v", got.EffectiveNameBlocks())
	}
	// 自定义：原样保留
	if len(probe.Groups[2].NameBlocks) != 1 || probe.Groups[2].NameBlocks[0].Type != config.NameBlockCountry {
		t.Errorf("自定义组往返不符: %+v", probe.Groups[2].NameBlocks)
	}
}
