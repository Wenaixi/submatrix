package script_test

import (
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/converter/model"
	"github.com/Wenaixi/submatrix/converter/processor"
	_ "github.com/Wenaixi/submatrix/converter/script"
)

// goja 对 Go 传入的 []any 是只读视图：
// 脚本里 push / unshift / splice 静默不生效，也不报错。
// 这是最危险的一类缺陷——脚本看起来执行成功了，改动全丢了。
//
// 官方在 Node.js 下数组是原生 JS 对象，完全可写。
// 因此注入前必须转成真正的 JS 对象（JSON 往返最可靠）。

// 函数式脚本对 proxies 做 filter 后返回新数组，也要真实生效
func TestScriptFunctionFormFilterApplies(t *testing.T) {
	ps := []model.Proxy{
		mkNode("HK-01", nil),
		mkNode("US-01", nil),
		mkNode("HK-02", nil),
	}
	ops := []processor.Operator{{
		Type: "Script Operator",
		Args: map[string]any{"content": `
function operator(proxies, targetPlatform, context) {
    return proxies.filter(function (p) { return p.name.indexOf("HK") === 0; });
}`},
	}}

	got, err := processor.Run(ps, ops)
	if err != nil {
		t.Fatalf("执行失败: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("过滤后节点数 = %d, want 2", len(got))
	}
}

// 文件模式：main(config) 里对数组 unshift 必须真实生效
func TestScriptFileModeArrayMutation(t *testing.T) {
	content := `rules:
  - DOMAIN,keep.example.com,PROXY
`
	in := processor.Input{
		Content: content,
		File:    map[string]any{"name": "mihomo", "type": "mihomoConfig"},
		Options: map[string]any{},
	}
	code := `
function main(config) {
    config.rules.unshift("DOMAIN,added.example.com,PROXY");
    return config;
}`

	out, err := processor.RunInput(in, []processor.Operator{{
		Type: "Script Operator",
		Args: map[string]any{"content": code},
	}})
	if err != nil {
		t.Fatalf("执行失败: %v", err)
	}
	if !strings.Contains(out.Content, "added.example.com") {
		t.Fatalf("unshift 未生效:\n%s", out.Content)
	}
	if !strings.Contains(out.Content, "keep.example.com") {
		t.Fatalf("原有规则丢失:\n%s", out.Content)
	}
}
