package app

import (
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
	"github.com/goccy/go-yaml"
)

// TestDropNilTristateKeysProbeMismatchFailsClosed 钉住 Web 保存链的失败关闭：
// 探针与组数不符时不得原样返回 out 假装成功，否则三态删键被绕过且调用方收到 nil 错误。
func TestDropNilTristateKeysProbeMismatchFailsClosed(t *testing.T) {
	out := []byte("listen-port: ':8199'\n")
	groups := []config.GroupConfig{{Name: "g1"}}
	if _, err := dropNilTristateKeys(out, groups); err == nil {
		t.Fatal("探针与组数不符应返回错误（fail-closed），禁止原样返回 out 并以 nil 错误假成功")
	}
}

// TestGroupTristateRoundTripThroughMarshalBlock 走 Web 保存链的段落替换：
// NameBlocks 与 FilterProtocols 各取 nil / 显式空 / 自定义共九组，经
// marshalGroupsBlock + replaceTopLevelSection 嵌回含顶层注释、CRLF 的原文，
// 断言键存在性、重载 nil 性与 ResolveGroup 生效值，并确认 groups 块之外逐字节不变、
// 不混入裸 LF。
func TestGroupTristateRoundTripThroughMarshalBlock(t *testing.T) {
	customBlocks := []config.NameBlock{{Type: config.NameBlockCountry}, {Type: config.NameBlockCustom, Text: "X"}}
	customProtocols := []string{"vless", "http"}
	cases := []struct {
		label     string
		blocks    []config.NameBlock
		protocols []string
	}{
		{"nil/nil", nil, nil},
		{"nil/empty", nil, []string{}},
		{"nil/custom", nil, customProtocols},
		{"empty/nil", []config.NameBlock{}, nil},
		{"empty/empty", []config.NameBlock{}, []string{}},
		{"empty/custom", []config.NameBlock{}, customProtocols},
		{"custom/nil", customBlocks, nil},
		{"custom/empty", customBlocks, []string{}},
		{"custom/custom", customBlocks, customProtocols},
	}

	// 原文：顶层注释 + CRLF + groups 段 + 其它顶层键 + 尾注释。
	const prefix = "# 顶层注释：保留我\r\napi-key: 'secret-key'\r\n\r\n# 分组配置说明\r\n"
	const oldGroup = "groups:\r\n- name: old\r\n  remark: 旧组\r\n  urls:\r\n  - https://old.example/x.yaml\r\n"
	const suffix = "\r\n# listen-port 的说明（属于下一个键）\r\nlisten-port: ':8199'\r\nother-key: 'keep-me'\r\n\r\n# 末尾注释\r\n"
	src := prefix + oldGroup + suffix

	global := *config.OriginDefaultConfig
	for _, c := range cases {
		t.Run(c.label, func(t *testing.T) {
			groups := []config.GroupConfig{{
				Name:            "g1",
				URLs:            []string{"https://a.example/x.yaml"},
				NameBlocks:      c.blocks,
				FilterProtocols: c.protocols,
			}}
			block, err := marshalGroupsBlock(groups)
			if err != nil {
				t.Fatalf("marshalGroupsBlock: %v", err)
			}
			out := replaceTopLevelSection(src, "groups", block)

			// groups 块之外逐字节不变：前缀与后缀原样。
			if !strings.HasPrefix(out, prefix) {
				t.Fatalf("groups 块之前的原文被改动:\n%q", out)
			}
			if !strings.HasSuffix(out, suffix) {
				t.Fatalf("groups 块之后的原文被改动:\n%q", out)
			}
			if len(out) < len(prefix)+len(suffix) {
				t.Fatalf("输出比块外原文还短，结构异常:\n%q", out)
			}
			newGroupBlock := out[len(prefix) : len(out)-len(suffix)]
			if !strings.HasPrefix(newGroupBlock, "groups:") {
				t.Errorf("替换后的 groups 段应以 groups: 开头，实际:\n%q", newGroupBlock)
			}
			if strings.Contains(out, "name: old") {
				t.Errorf("旧组内容未移除:\n%s", out)
			}
			if !strings.Contains(newGroupBlock, "name: g1") {
				t.Errorf("新组未写入:\n%s", newGroupBlock)
			}
			// CRLF 一致性：不允许出现裸 LF（\n 前面不是 \r）。
			for i := 0; i < len(out); i++ {
				if out[i] == '\n' && (i == 0 || out[i-1] != '\r') {
					t.Fatalf("位置 %d 出现裸 LF，破坏 CRLF 一致性:\n%q", i, out)
				}
			}

			// 解析回强类型 GroupConfig；同时确认其它顶层键仍在。
			var decoded struct {
				Groups     []config.GroupConfig `yaml:"groups"`
				ListenPort string               `yaml:"listen-port"`
				OtherKey   string               `yaml:"other-key"`
				APIKey     string               `yaml:"api-key"`
			}
			if err := yaml.Unmarshal([]byte(out), &decoded); err != nil {
				t.Fatalf("往返结果不是合法 YAML: %v\n%s", err, out)
			}
			if decoded.ListenPort != ":8199" || decoded.OtherKey != "keep-me" || decoded.APIKey != "secret-key" {
				t.Errorf("其它顶层键被改动: %+v", decoded)
			}
			if len(decoded.Groups) != 1 {
				t.Fatalf("重载组数=%d，期望 1\n%s", len(decoded.Groups), out)
			}
			g := decoded.Groups[0]
			if g.Name != "g1" {
				t.Errorf("name=%q，期望 g1", g.Name)
			}

			// nil 性与值保留。
			if c.blocks == nil {
				if g.NameBlocks != nil {
					t.Errorf("NameBlocks 应为 nil，实际 %#v", g.NameBlocks)
				}
			} else if g.NameBlocks == nil || len(g.NameBlocks) != len(c.blocks) {
				t.Errorf("NameBlocks 应为非 nil 且长度 %d，实际 %#v", len(c.blocks), g.NameBlocks)
			} else if len(c.blocks) == 2 &&
				(g.NameBlocks[0].Type != config.NameBlockCountry ||
					g.NameBlocks[1].Type != config.NameBlockCustom || g.NameBlocks[1].Text != "X") {
				t.Errorf("自定义 NameBlocks 值被改动: %#v", g.NameBlocks)
			}
			if c.protocols == nil {
				if g.FilterProtocols != nil {
					t.Errorf("FilterProtocols 应为 nil，实际 %#v", g.FilterProtocols)
				}
			} else if g.FilterProtocols == nil || len(g.FilterProtocols) != len(c.protocols) {
				t.Errorf("FilterProtocols 应为非 nil 且长度 %d，实际 %#v", len(c.protocols), g.FilterProtocols)
			} else if len(c.protocols) == 2 &&
				(g.FilterProtocols[0] != "vless" || g.FilterProtocols[1] != "http") {
				t.Errorf("自定义 FilterProtocols 值被改动: %#v", g.FilterProtocols)
			}

			// 键存在性：直接从整份输出解析成 map 逐键检查。
			var raw struct {
				Groups []map[string]any `yaml:"groups"`
			}
			if err := yaml.Unmarshal([]byte(out), &raw); err != nil {
				t.Fatalf("输出无法按 map 解析: %v\n%s", err, out)
			}
			if len(raw.Groups) != 1 {
				t.Fatalf("map 解析组数=%d，期望 1", len(raw.Groups))
			}
			m := raw.Groups[0]
			if _, has := m["name-blocks"]; has != (c.blocks != nil) {
				t.Errorf("name-blocks 键存在=%v，期望 %v", has, c.blocks != nil)
			}
			if _, has := m["filter-protocols"]; has != (c.protocols != nil) {
				t.Errorf("filter-protocols 键存在=%v，期望 %v", has, c.protocols != nil)
			}

			// ResolveGroup 生效值：nil 继承、显式空覆盖、自定义原样。
			res := config.ResolveGroup(g, global)
			switch {
			case c.blocks == nil:
				if len(res.NameBlocks) != len(global.NameBlocks) {
					t.Errorf("nil NameBlocks 应继承全局默认块 %d 个，实际 %d", len(global.NameBlocks), len(res.NameBlocks))
				}
				for j := range global.NameBlocks {
					if j < len(res.NameBlocks) && res.NameBlocks[j].Type != global.NameBlocks[j].Type {
						t.Errorf("继承块[%d]=%q，期望 %q", j, res.NameBlocks[j].Type, global.NameBlocks[j].Type)
					}
				}
				if eff := res.EffectiveNameBlocks(); len(eff) != len(global.NameBlocks) {
					t.Errorf("生效块数=%d，期望 %d", len(eff), len(global.NameBlocks))
				}
			case len(c.blocks) == 0:
				if res.EffectiveNameBlocks() != nil {
					t.Errorf("显式空 NameBlocks 生效应为 nil（走旧规则），实际 %#v", res.EffectiveNameBlocks())
				}
			default:
				if len(res.NameBlocks) != 2 || res.NameBlocks[0].Type != config.NameBlockCountry ||
					res.NameBlocks[1].Type != config.NameBlockCustom || res.NameBlocks[1].Text != "X" {
					t.Errorf("自定义 NameBlocks 生效值被改动: %#v", res.NameBlocks)
				}
			}
			switch {
			case c.protocols == nil:
				if len(res.FilterProtocols) != 1 || res.FilterProtocols[0] != "http" {
					t.Errorf("nil FilterProtocols 生效应为默认 [http]，实际 %#v", res.FilterProtocols)
				}
			case len(c.protocols) == 0:
				if res.FilterProtocols == nil || len(res.FilterProtocols) != 0 {
					t.Errorf("显式空 FilterProtocols 生效应为非 nil 空，实际 %#v", res.FilterProtocols)
				}
			default:
				if len(res.FilterProtocols) != 2 || res.FilterProtocols[0] != "vless" || res.FilterProtocols[1] != "http" {
					t.Errorf("自定义 FilterProtocols 生效值被改动: %#v", res.FilterProtocols)
				}
			}
		})
	}
}
