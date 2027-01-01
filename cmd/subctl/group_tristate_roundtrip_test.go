package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Wenaixi/submatrix/config"
	"github.com/goccy/go-yaml"
)

// TestGroupTristateRoundTripThroughSaveConfig 走 CLI 整份保存：九组三态组合
// （NameBlocks 与 FilterProtocols 各取 nil / 显式空 / 自定义）经 saveConfig
// 落盘后重新读回，只断言可解析、键存在或缺失、nil 性与 ResolveGroup 生效值；
// CLI 不承诺注释、键序或 LF，故不做这些断言。
func TestGroupTristateRoundTripThroughSaveConfig(t *testing.T) {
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

	global := *config.OriginDefaultConfig
	for _, c := range cases {
		t.Run(c.label, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "config.yaml")
			// 初始最小配置：磁盘上没有 groups，避免额外未知键干扰本次三态往返。
			if err := os.WriteFile(path, []byte("listen-port: ':8199'\napi-key: 'k1234567890'\n"), 0o600); err != nil {
				t.Fatalf("写原配置失败: %v", err)
			}
			cfg, err := loadConfig(path)
			if err != nil {
				t.Fatalf("加载原配置失败: %v", err)
			}
			cfg.Groups = []config.GroupConfig{{
				Name:            "g1",
				URLs:            []string{"https://a.example/x.yaml"},
				NameBlocks:      c.blocks,
				FilterProtocols: c.protocols,
			}}
			// 一次与三态无关的显式改动，确保 saveConfig 真的整份写回。
			cfg.ListenPort = ":18210"
			if err := saveConfig(path, cfg); err != nil {
				t.Fatalf("saveConfig: %v", err)
			}

			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("读回文件失败: %v", err)
			}
			// 可解析（整份 YAML 与强类型都要过）。
			if err := yaml.Unmarshal(raw, &map[string]any{}); err != nil {
				t.Fatalf("保存结果不是合法 YAML: %v\n%s", err, raw)
			}
			got, err := loadConfig(path)
			if err != nil {
				t.Fatalf("重载失败: %v", err)
			}
			if len(got.Groups) != 1 {
				t.Fatalf("重载组数=%d，期望 1\n%s", len(got.Groups), raw)
			}
			g := got.Groups[0]
			if g.Name != "g1" {
				t.Errorf("name=%q，期望 g1", g.Name)
			}

			// 键存在性：从磁盘 YAML 解析成 map 逐键检查。
			var probe struct {
				Groups []map[string]any `yaml:"groups"`
			}
			if err := yaml.Unmarshal(raw, &probe); err != nil {
				t.Fatalf("按 map 解析失败: %v\n%s", err, raw)
			}
			if len(probe.Groups) != 1 {
				t.Fatalf("map 解析组数=%d，期望 1", len(probe.Groups))
			}
			m := probe.Groups[0]
			if _, has := m["name-blocks"]; has != (c.blocks != nil) {
				t.Errorf("name-blocks 键存在=%v，期望 %v\n%s", has, c.blocks != nil, raw)
			}
			if _, has := m["filter-protocols"]; has != (c.protocols != nil) {
				t.Errorf("filter-protocols 键存在=%v，期望 %v\n%s", has, c.protocols != nil, raw)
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
