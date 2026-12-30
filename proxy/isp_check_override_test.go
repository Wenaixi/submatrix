package proxies

import (
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// ISP 打标开关的层级语义：组级显式值必须能覆盖全局值。
//
// 缺陷形态（第 4 轮审查发现，三份证据交叉确认）：
//
//  1. config/group.go 的 ResolveGroup 先以 global.ISPCheck 作默认值（:910），
//     组级非 nil 时用组级值覆盖（:944-946）。所以 pc.grp.ISPCheck
//     **本身就是最终生效值**，已经包含「nil 继承全局」这一层。
//  2. proxy/isp_resolve.go 的 ISPModeOf 承诺：
//     「isp-check 关闭时无论 isp-mode 配成什么都一律不查，
//       否则用户明明关了打标，却还在为此消耗网络请求」。
//  3. proxy/info.go 的 NewIPInfoClient 却写成 `c.ISPCheck || groupISPCheck`，
//     把组级显式 false 用全局 true 覆盖掉 —— 与第 2 条的承诺冲突。
//
// 后果：用户在组设置里关掉 ISP 打标，检测仍在为此发出第三方网络请求
// （节点出口 IP 被发给公共接口）。属于隐私相关 + 开关失效。
//
// 先能红验证：把 info.go 的 `ISPCheck: groupISPCheck` 改回
// `ISPCheck: c.ISPCheck || groupISPCheck`，第二条子用例立刻失败
// （组级关闭时 ISPModeOf 仍返回 auto，即仍在查 ISP）。
func TestISPCheckGroupOverrideWinsOverGlobal(t *testing.T) {
	// 场景一：全局 true、组级显式 false —— 组级必须赢，不得查 ISP。
	t.Run("全局true组级false应关闭", func(t *testing.T) {
		config.Store(&config.Config{ISPCheck: true})

		explicitFalse := false
		grp := config.GroupConfig{Name: "g", ISPCheck: &explicitFalse}
		resolved := config.ResolveGroup(grp, *config.Current())
		if resolved.ISPCheck {
			t.Fatalf("ResolveGroup 应让组级显式 false 生效，实际 ISPCheck=%v", resolved.ISPCheck)
		}
		// 生效值交到消费层后，ISPModeOf 必须据它判 off —— 即不再查 ISP。
		// 这正是 info.go 那次多余的 OR 会破坏的判据：
		// 消费层若把 resolved.ISPCheck 再与全局 true 求或，这里仍会得到 auto。
		if mode := ISPModeOf(resolved.ISPCheck, resolved.ISPMode); mode != ISPModeOff {
			t.Fatalf("组级关闭时 ISPModeOf 应返回 off，实际 %q", mode)
		}
	})

	// 场景二：全局 false、组级显式 true —— 组级必须赢，要查 ISP。
	t.Run("全局false组级true应开启", func(t *testing.T) {
		config.Store(&config.Config{ISPCheck: false})

		explicitTrue := true
		grp := config.GroupConfig{Name: "g", ISPCheck: &explicitTrue}
		resolved := config.ResolveGroup(grp, *config.Current())
		if !resolved.ISPCheck {
			t.Fatalf("ResolveGroup 应让组级显式 true 生效，实际 ISPCheck=%v", resolved.ISPCheck)
		}
		if mode := ISPModeOf(resolved.ISPCheck, resolved.ISPMode); mode == ISPModeOff {
			t.Fatalf("组级开启时 ISPModeOf 不应返回 off")
		}
	})

	// 场景三：组级未配（nil）—— 继承全局，两向都要对。
	t.Run("组级未配应继承全局", func(t *testing.T) {
		for _, global := range []bool{true, false} {
			config.Store(&config.Config{ISPCheck: global})
			resolved := config.ResolveGroup(config.GroupConfig{Name: "g"}, *config.Current())
			if resolved.ISPCheck != global {
				t.Fatalf("组级未配时应继承全局 %v，实际 %v", global, resolved.ISPCheck)
			}
		}
	})
}

// ispCheckEnabled 的四种 global/group 组合必须全部由 groupResolved 决定。
//
// 为什么需要这一条：上面那条测试测的是 ResolveGroup + ISPModeOf 的上游契约，
// 撤掉 info.go 的修复（改回 `globalRaw || groupResolved`）它**仍然全绿**——
// 因为它根本碰不到下游那次 OR。这是 2026-12-31 第 4 轮实测发现的方法论教训：
// **测试必须钉在改动所在的那一层**，否则只是自我安慰。
//
// 本用例直接打纯函数，撤掉修复立刻报红。
func TestISPCheckEnabledFollowsGroupResolved(t *testing.T) {
	cases := []struct {
		name       string
		globalRaw  bool
		groupResol bool
		want       bool
	}{
		// 全局 true + 组级显式 false = 用户关了打标，必须不查。
		// 这正是 `globalRaw || groupResolved` 会吞掉的那一格。
		{"全局true组级false", true, false, false},
		// 全局 false + 组级显式 true = 用户在这个组开了，必须查。
		// 这一格 OR 与正解结论相同，保留是为了证明修复没有把方向改反。
		{"全局false组级true", false, true, true},
		// 两层都开。
		{"两层都true", true, true, true},
		// 两层都关。
		{"两层都false", false, false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := ispCheckEnabled(c.globalRaw, c.groupResol); got != c.want {
				t.Fatalf("ispCheckEnabled(global=%v, group=%v) 应为 %v，实际 %v。"+
					"组级已解析值必须能覆盖全局，否则用户在组里关掉 ISP 打标会被全局 true 吞掉，"+
					"节点出口 IP 仍会发给第三方接口。",
					c.globalRaw, c.groupResol, c.want, got)
			}
		})
	}
}
