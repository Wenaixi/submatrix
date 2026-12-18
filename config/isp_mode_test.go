package config

import (
	"strings"
	"testing"
)

// 守护组级 isp-mode 继承：组级留空必须继承全局，组级非空必须覆盖全局。
//
// 为什么值得测：这类「三态字段」最容易犯的退化是「组级配了却没生效」，
// 而它不会报错、不会 panic，只会让用户的配置静默失灵。
func TestResolveGroupISPModeInheritance(t *testing.T) {
	strPtr := func(s string) *string { return &s }

	t.Run("组级留空继承全局", func(t *testing.T) {
		global := Config{ISPCheck: true, ISPMode: "local"}
		g := GroupConfig{Name: "g1"}
		res := ResolveGroup(g, global)

		if res.ISPMode != "local" {
			t.Errorf("应继承全局 isp-mode=local，得到 %q", res.ISPMode)
		}
		if !res.ISPCheck {
			t.Errorf("应继承全局 isp-check=true")
		}
	})

	t.Run("组级非空覆盖全局", func(t *testing.T) {
		global := Config{ISPCheck: true, ISPMode: "auto"}
		g := GroupConfig{Name: "g2", ISPMode: strPtr("off")}
		res := ResolveGroup(g, global)

		if res.ISPMode != "off" {
			t.Errorf("组级应覆盖为 off，得到 %q", res.ISPMode)
		}
	})

	t.Run("组级显式空串覆盖全局并对齐auto口径", func(t *testing.T) {
		global := Config{ISPCheck: true, ISPMode: "off"}
		g := GroupConfig{Name: "g3", ISPMode: strPtr("   ")}
		res := ResolveGroup(g, global)

		if res.ISPMode != "" {
			t.Errorf("组级非 nil 空串应归一为 \"\" 并覆盖全局，得到 %q", res.ISPMode)
		}
		if res.ISPMode == "off" {
			t.Errorf("组级空串不得回落全局 off（消费端 ISPModeOf 口径为 auto）")
		}
	})

	t.Run("组级空串覆盖全局off", func(t *testing.T) {
		global := Config{ISPCheck: true, ISPMode: "off"}
		g := GroupConfig{Name: "g3b", ISPMode: strPtr("")}
		res := ResolveGroup(g, global)

		if res.ISPMode == "off" || res.ISPMode != "" {
			t.Errorf("全局 off + 组级 \"\" 应覆盖为非 off，得到 %q", res.ISPMode)
		}
	})

	t.Run("组级 isp-check 关闭时仍保留模式值", func(t *testing.T) {
		// 模式与开关各自独立：开关决定「显不显示」，模式决定「怎么查」。
		// 关闭时模式被解析成 off 是 proxy 层的事，配置层只负责携带。
		global := Config{ISPCheck: false, ISPMode: "auto"}
		g := GroupConfig{Name: "g4"}
		res := ResolveGroup(g, global)

		if res.ISPCheck {
			t.Errorf("全局 isp-check=false 时组级应继承 false")
		}
		if strings.TrimSpace(res.ISPMode) != "auto" {
			t.Errorf("模式应原样继承 auto，得到 %q", res.ISPMode)
		}
	})
}
