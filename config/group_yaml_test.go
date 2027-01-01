package config

import (
	"bytes"
	"strings"
	"testing"

	"github.com/goccy/go-yaml"
)

// 九个三态组合：NameBlocks 与 FilterProtocols 各自取 nil / 显式空 / 自定义。
// 期望值全部手写得出，不调用被测函数推导。
func tristateCases() []struct {
	label          string
	blocks         []NameBlock
	protocols      []string
	wantBlockKey   bool
	wantProtoKey   bool
	wantBlocksNil  bool
	wantBlocksLen  int
	wantProtoNil   bool
	wantProtoCount int
} {
	customBlocks := []NameBlock{{Type: NameBlockCountry}, {Type: NameBlockCustom, Text: "X"}}
	customProtocols := []string{"vless", "http"}
	// 顺序：外层 NameBlocks（nil / 空 / 自定义） × 内层 FilterProtocols（nil / 空 / 自定义）。
	return []struct {
		label          string
		blocks         []NameBlock
		protocols      []string
		wantBlockKey   bool
		wantProtoKey   bool
		wantBlocksNil  bool
		wantBlocksLen  int
		wantProtoNil   bool
		wantProtoCount int
	}{
		{"nil/nil", nil, nil, false, false, true, 0, true, 0},
		{"nil/空", nil, []string{}, false, true, true, 0, false, 0},
		{"nil/自定义", nil, customProtocols, false, true, true, 0, false, 2},
		{"空/nil", []NameBlock{}, nil, true, false, false, 0, true, 0},
		{"空/空", []NameBlock{}, []string{}, true, true, false, 0, false, 0},
		{"空/自定义", []NameBlock{}, customProtocols, true, true, false, 0, false, 2},
		{"自定义/nil", customBlocks, nil, true, false, false, 2, true, 0},
		{"自定义/空", customBlocks, []string{}, true, true, false, 2, false, 0},
		{"自定义/自定义", customBlocks, customProtocols, true, true, false, 2, false, 2},
	}
}

func mustTristateGroups(t *testing.T, cases []struct {
	label          string
	blocks         []NameBlock
	protocols      []string
	wantBlockKey   bool
	wantProtoKey   bool
	wantBlocksNil  bool
	wantBlocksLen  int
	wantProtoNil   bool
	wantProtoCount int
}) []GroupConfig {
	t.Helper()
	groups := make([]GroupConfig, 0, len(cases))
	for i, c := range cases {
		groups = append(groups, GroupConfig{
			Name:            "g" + string(rune('0'+i)),
			URLs:            []string{"https://a.example/x.yaml"},
			NameBlocks:      c.blocks,
			FilterProtocols: c.protocols,
		})
	}
	return groups
}

func TestStripNilGroupTristateKeysRoundTrip(t *testing.T) {
	cases := tristateCases()
	groups := mustTristateGroups(t, cases)
	// 顺手加入其它顶层键，验证删键不碰它们。
	in, err := yaml.Marshal(map[string]any{
		"listen-port": ":8199",
		"api-key":     "secret-key",
		"groups":      groups,
		"custom-top":  map[string]any{"keep": "yes"},
	})
	if err != nil {
		t.Fatalf("构造输入失败: %v", err)
	}

	out, err := StripNilGroupTristateKeys(in, groups)
	if err != nil {
		t.Fatalf("StripNilGroupTristateKeys: %v", err)
	}

	var probe map[string]any
	if err := yaml.Unmarshal(out, &probe); err != nil {
		t.Fatalf("输出不是合法 YAML: %v\n%s", err, out)
	}
	// 其它顶层键原样保留，不丢不改。
	if probe["listen-port"] != ":8199" {
		t.Errorf("listen-port 被改动: %v", probe["listen-port"])
	}
	if probe["api-key"] != "secret-key" {
		t.Errorf("api-key 被改动: %v", probe["api-key"])
	}
	if top, ok := probe["custom-top"].(map[string]any); !ok || top["keep"] != "yes" {
		t.Errorf("custom-top 被改动: %#v", probe["custom-top"])
	}
	rawGroups, ok := probe["groups"].([]any)
	if !ok || len(rawGroups) != len(cases) {
		t.Fatalf("输出 groups 解析异常: %#v", probe["groups"])
	}
	// 键存在性按组逐一检查。
	for i, c := range cases {
		m, ok := rawGroups[i].(map[string]any)
		if !ok {
			t.Fatalf("第 %d 组不是 map: %#v", i, rawGroups[i])
		}
		if _, has := m["name-blocks"]; has != c.wantBlockKey {
			t.Errorf("%s: name-blocks 键存在=%v，期望 %v（组内容 %#v）", c.label, has, c.wantBlockKey, m)
		}
		if _, has := m["filter-protocols"]; has != c.wantProtoKey {
			t.Errorf("%s: filter-protocols 键存在=%v，期望 %v（组内容 %#v）", c.label, has, c.wantProtoKey, m)
		}
	}

	// 重载为强类型，断言 nil 性与值保留。
	var decoded struct {
		Groups []GroupConfig `yaml:"groups"`
	}
	if err := yaml.Unmarshal(out, &decoded); err != nil {
		t.Fatalf("输出无法解析为 GroupConfig: %v\n%s", err, out)
	}
	if len(decoded.Groups) != len(cases) {
		t.Fatalf("重载组数=%d，期望 %d", len(decoded.Groups), len(cases))
	}
	for i, c := range cases {
		g := decoded.Groups[i]
		if c.wantBlocksNil {
			if g.NameBlocks != nil {
				t.Errorf("%s: NameBlocks 应为 nil，实际 %#v", c.label, g.NameBlocks)
			}
		} else {
			if g.NameBlocks == nil || len(g.NameBlocks) != c.wantBlocksLen {
				t.Errorf("%s: NameBlocks 应为非 nil 且长度 %d，实际 %#v", c.label, c.wantBlocksLen, g.NameBlocks)
			}
		}
		if c.wantProtoNil {
			if g.FilterProtocols != nil {
				t.Errorf("%s: FilterProtocols 应为 nil，实际 %#v", c.label, g.FilterProtocols)
			}
		} else {
			if g.FilterProtocols == nil || len(g.FilterProtocols) != c.wantProtoCount {
				t.Errorf("%s: FilterProtocols 应为非 nil 且长度 %d，实际 %#v", c.label, c.wantProtoCount, g.FilterProtocols)
			}
			if c.wantProtoCount == 2 && (g.FilterProtocols[0] != "vless" || g.FilterProtocols[1] != "http") {
				t.Errorf("%s: 自定义协议值被改动: %#v", c.label, g.FilterProtocols)
			}
		}
		// 自定义块的完整值保留。
		if !c.wantBlocksNil && c.wantBlocksLen == 2 {
			if g.NameBlocks[0].Type != NameBlockCountry ||
				g.NameBlocks[1].Type != NameBlockCustom || g.NameBlocks[1].Text != "X" {
				t.Errorf("%s: 自定义块值被改动: %#v", c.label, g.NameBlocks)
			}
		}
	}

	// ResolveGroup 生效值：nil 继承、显式空覆盖、自定义原样。
	global := *OriginDefaultConfig
	for i, c := range cases {
		res := ResolveGroup(decoded.Groups[i], global)
		switch {
		case c.wantBlocksNil:
			if len(res.NameBlocks) != len(global.NameBlocks) {
				t.Errorf("%s: nil NameBlocks 应继承全局默认块（%d），实际 %d", c.label, len(global.NameBlocks), len(res.NameBlocks))
			}
			for j := range global.NameBlocks {
				if j < len(res.NameBlocks) && res.NameBlocks[j].Type != global.NameBlocks[j].Type {
					t.Errorf("%s: 继承块[%d]=%q，期望 %q", c.label, j, res.NameBlocks[j].Type, global.NameBlocks[j].Type)
				}
			}
			if eff := res.EffectiveNameBlocks(); len(eff) != len(global.NameBlocks) {
				t.Errorf("%s: 生效块数=%d，期望 %d", c.label, len(eff), len(global.NameBlocks))
			}
		case c.wantBlocksLen == 0:
			if res.EffectiveNameBlocks() != nil {
				t.Errorf("%s: 显式空 NameBlocks 生效应为 nil（走旧规则），实际 %#v", c.label, res.EffectiveNameBlocks())
			}
		default:
			if len(res.NameBlocks) != 2 || res.NameBlocks[0].Type != NameBlockCountry ||
				res.NameBlocks[1].Type != NameBlockCustom || res.NameBlocks[1].Text != "X" {
				t.Errorf("%s: 自定义 NameBlocks 生效值被改动: %#v", c.label, res.NameBlocks)
			}
		}
		switch {
		case c.wantProtoNil:
			if len(res.FilterProtocols) != 1 || res.FilterProtocols[0] != "http" {
				t.Errorf("%s: nil FilterProtocols 生效应为默认 [http]，实际 %#v", c.label, res.FilterProtocols)
			}
		case c.wantProtoCount == 0:
			if res.FilterProtocols == nil || len(res.FilterProtocols) != 0 {
				t.Errorf("%s: 显式空 FilterProtocols 生效应为非 nil 空，实际 %#v", c.label, res.FilterProtocols)
			}
		default:
			if len(res.FilterProtocols) != 2 || res.FilterProtocols[0] != "vless" || res.FilterProtocols[1] != "http" {
				t.Errorf("%s: 自定义 FilterProtocols 生效值被改动: %#v", c.label, res.FilterProtocols)
			}
		}
	}
}

func TestStripNilGroupTristateKeysNoNilReturnsInputUnchanged(t *testing.T) {
	// 两组字段全非 nil（显式空与自定义），没有任何 nil 时不得重排、不得解析。
	groups := []GroupConfig{
		{Name: "a", URLs: []string{"https://a.example/x.yaml"}, NameBlocks: []NameBlock{}, FilterProtocols: []string{}},
		{Name: "b", URLs: []string{"https://a.example/x.yaml"}, NameBlocks: []NameBlock{{Type: NameBlockCustom, Text: "Y"}}, FilterProtocols: []string{"vless"}},
	}
	in, err := yaml.Marshal(map[string]any{"groups": groups})
	if err != nil {
		t.Fatalf("构造输入失败: %v", err)
	}
	out, err := StripNilGroupTristateKeys(in, groups)
	if err != nil {
		t.Fatalf("无 nil 字段不应报错: %v", err)
	}
	if !bytes.Equal(out, in) {
		t.Fatalf("无 nil 字段必须原样返回；输入:\n%s\n输出:\n%s", in, out)
	}
	if len(in) > 0 && &out[0] != &in[0] {
		t.Fatalf("无 nil 字段应直接返回原入参切片，不得复制或重序列化")
	}

	// 不解析的直接证据：非法 YAML 加上无 nil 组也必须原样返回且不报错。
	broken := []byte("groups: [broken\n")
	out, err = StripNilGroupTristateKeys(broken, groups)
	if err != nil {
		t.Fatalf("无 nil 字段不应解析输入，非法 YAML 也应原样返回: %v", err)
	}
	if !bytes.Equal(out, broken) {
		t.Fatalf("无 nil 字段必须原样返回字节，实际 %q", out)
	}
}

func TestStripNilGroupTristateKeysProbeErrors(t *testing.T) {
	// 每组传入都含 nil 字段（NameBlocks nil），确保进入探针分支。
	groups := []GroupConfig{{Name: "g1"}}
	cases := []struct {
		name  string
		input string
	}{
		{"缺 groups 键", "listen-port: ':8199'\n"},
		{"groups 为 null", "groups: null\n"},
		{"groups 为空值", "groups:\n"},
		{"groups 非切片", "groups: not-a-list\n"},
		{"groups 为 map", "groups:\n  k: v\n"},
		{"组数偏少", "groups:\n  - name: g1\n  - name: g2\n"},
		{"组数偏多", "groups: []\n"},
		{"元素非 map", "groups:\n  - just-a-string\n"},
		{"元素为 null", "groups:\n  - null\n"},
		{"非法 YAML", "groups: [unclosed\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := StripNilGroupTristateKeys([]byte(c.input), groups); err == nil {
				t.Fatalf("输入 %q 应返回错误（fail-closed），实际 nil", c.input)
			}
		})
	}
}

func TestStripNilGroupTristateKeysValidatesEveryElementNotOnlyNilGroups(t *testing.T) {
	// 第一组两个字段都非 nil（无需删键），第二组才是 nil。逐项必须是 map 是
	// 整个探针的契约，第一组元素非 map 同样必须报错。
	groups := []GroupConfig{
		{Name: "first", NameBlocks: []NameBlock{}, FilterProtocols: []string{}},
		{Name: "second"},
	}
	input := "groups:\n  - not-a-map\n  - name: second\n"
	if _, err := StripNilGroupTristateKeys([]byte(input), groups); err == nil {
		t.Fatal("任意一项不是 map 都应报错，不能只检查需要删键的组")
	}
}

func TestStripNilGroupTristateKeysKeepsOrderAndDoesNotValidateNames(t *testing.T) {
	// 组名不为空、含空名，且顺序刻意倒序；函数不校验组名、不排序。
	groups := []GroupConfig{
		{Name: "zeta"},
		{Name: ""},
		{Name: "alpha"},
	}
	in, err := yaml.Marshal(map[string]any{"groups": groups})
	if err != nil {
		t.Fatalf("构造输入失败: %v", err)
	}
	out, err := StripNilGroupTristateKeys(in, groups)
	if err != nil {
		t.Fatalf("StripNilGroupTristateKeys: %v", err)
	}
	var probe struct {
		Groups []map[string]any `yaml:"groups"`
	}
	if err := yaml.Unmarshal(out, &probe); err != nil {
		t.Fatalf("输出无法解析: %v\n%s", err, out)
	}
	if len(probe.Groups) != 3 {
		t.Fatalf("组数=%d，期望 3", len(probe.Groups))
	}
	wantNames := []string{"zeta", "", "alpha"}
	for i, want := range wantNames {
		if got, _ := probe.Groups[i]["name"].(string); got != want {
			t.Errorf("groups[%d].name=%q，期望 %q（不得校验或重排）", i, got, want)
		}
	}
	if strings.Contains(string(out), "name-blocks") || strings.Contains(string(out), "filter-protocols") {
		t.Errorf("nil 字段对应键应全部删净:\n%s", out)
	}
}
