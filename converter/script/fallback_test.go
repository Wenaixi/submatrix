package script_test

import (
	"testing"

	"github.com/Wenaixi/submatrix/converter/model"
	"github.com/Wenaixi/submatrix/converter/processor"
)

// 官方 Vte 的降级链：先试函数式 operator，抛错后回落快捷式。
// 取证：sub-store.bundle.js offset 2556385（见 substore-official-script-contract）。
//
// 这个测试用箭头函数赋值写法，没有 "function operator" 字样。
// 旧实现靠字符串猜会误判成快捷式并逐节点执行，导致 operator 函数体
// 被当成语句跑一遍、结果全丢；正确行为是先试函数式。
func TestScriptOperatorArrowFunctionForm(t *testing.T) {
	ps := []model.Proxy{
		mkNode("HK-01", nil),
		mkNode("US-01", nil),
		mkNode("HK-02", nil),
	}
	ops := []processor.Operator{{
		Type: "Script Operator",
		Args: map[string]any{"content": `
const operator = (proxies, targetPlatform, context) =>
    proxies.filter(p => p.name.indexOf("HK") === 0);
`},
	}}

	got, err := processor.Run(ps, ops)
	if err != nil {
		t.Fatalf("执行失败: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("过滤后节点数 = %d, want 2（箭头函数式脚本未被识别）", len(got))
	}
	for _, p := range got {
		if len(p.Name()) < 2 || p.Name()[:2] != "HK" {
			t.Fatalf("过滤结果含非 HK 节点: %q", p.Name())
		}
	}
}

// 脚本里既没有 operator 也没有 $server 时（纯粹的无效脚本），
// 官方会走完两条分支都失败，然后抛出错误。这里验证不会静默丢节点。
func TestScriptOperatorInvalidScriptKeepsNodes(t *testing.T) {
	ps := []model.Proxy{mkNode("HK-01", nil), mkNode("US-01", nil)}
	ops := []processor.Operator{{
		Type: "Script Operator",
		Args: map[string]any{"content": `let x = 1;`},
	}}

	got, err := processor.Run(ps, ops)
	if err != nil {
		t.Fatalf("无效脚本不应让整条链路失败: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("节点数 = %d, want 2（不应丢节点）", len(got))
	}
}

// 函数式脚本内抛错时，官方会降级到快捷式；
// 快捷式也跑不通就保留原节点。验证不丢数据。
func TestScriptOperatorFunctionThrowsFallsBackSafely(t *testing.T) {
	ps := []model.Proxy{mkNode("HK-01", nil)}
	ops := []processor.Operator{{
		Type: "Script Operator",
		Args: map[string]any{"content": `
function operator(proxies, targetPlatform, context) {
    throw new Error("函数式故意抛错");
}
`},
	}}

	got, err := processor.Run(ps, ops)
	if err != nil {
		t.Fatalf("脚本抛错不应让整条链路失败: %v", err)
	}
	if len(got) != 1 || got[0].Name() != "HK-01" {
		t.Fatalf("节点应原样保留，实际: %v", got[0].ToMap())
	}
}
