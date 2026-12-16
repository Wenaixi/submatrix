package main

import (
	"fmt"
	"sort"

	"github.com/urfave/cli/v2"

	"github.com/Wenaixi/submatrix/config"
)

// presetCatalog 内置规则集目录：ID → 名称与说明。
// 模板文件实际从 assets/ 或 output/ 加载，见 save.fetchTemplateByPreset。
var presetCatalog = map[string][2]string{
	"pro_full": {"完整规则模板", "43 策略组 + 流媒体/AI 全分流（当前实际 126 组模板）"},
	"pro_lite": {"精简规则模板", "PRO-Lite 核心轻量策略组"},
	"acl4ssr":  {"ACL4SSR 经典", "经典 ACL4SSR 在线全量规则集"},
	// 键必须与 config.RulePresetDirectPure 完全一致（含 _pure 后缀）。
	// 曾写作 "direct"，而 save.fetchTemplateByPreset 的 switch 只认 "direct_pure"，
	// 用户照 `subctl presets` 提示设置 "direct" 会落进 default 分支，
	// 拿到 126 组全量模板 —— 与「纯节点直通」正好相反，且无任何报错。
	"direct_pure": {"纯节点直通", "仅节点列表，不注入任何策略组"},
	"custom":      {"自定义外链", "使用 overwrite-url 指定的外部模板"},
	"mrs":         {"MRS 官方规则集", "MetaCubeX 二进制规则集，加载最快（骨架 + 规则包）"},
	"sukka":       {"SukkA 规则集", "仅 text 格式，骨架 + 规则包"},
	"minimal":     {"极简规则集", "零第三方依赖，仅内置 GEOIP/GEOSITE（骨架 + 规则包）"},
}

// presetsCmd 查看内置规则集目录与各组的预设
var presetsCmd = &cli.Command{
	Name:  "presets",
	Usage: "查看规则集目录与各组的预设",
	Action: func(c *cli.Context) error {
		cfg, err := loadConfig(c.String("config"))
		if err != nil {
			return err
		}

		ids := make([]string, 0, len(presetCatalog))
		for id := range presetCatalog {
			ids = append(ids, id)
		}
		sort.Strings(ids)

		fmt.Println("可用规则集:")
		for _, id := range ids {
			info := presetCatalog[id]
			fmt.Printf("  %-10s %s\n", id, info[0])
			fmt.Printf("            %s\n", info[1])
		}

		fmt.Println("\n各组的预设:")
		for _, g := range cfg.Groups {
			fmt.Printf("  %-12s -> %s\n", g.Name, config.EffectiveRulePreset(g.RulePreset))
		}
		fmt.Println("\n如需给某个组换预设: subctl set groups.<序号>.rule-preset <id>")
		fmt.Println("自定义模板: preset=custom + overwrite-url")
		return nil
	},
}
