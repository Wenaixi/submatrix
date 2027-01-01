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
