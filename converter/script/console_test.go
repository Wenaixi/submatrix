package script_test

import (
	"testing"

	"github.com/Wenaixi/submatrix/converter/model"
	"github.com/Wenaixi/submatrix/converter/processor"
	_ "github.com/Wenaixi/submatrix/converter/script"
)

// 官方脚本大量使用 console.log 做调试输出，
// 官方代码里 catch 分支就是 `console.log(e.message ?? e)`。
//
// goja 默认没有 console，脚本一碰它就抛 ReferenceError 并中断执行。
// 这会让「YAML 解析失败仍继续处理」的容错分支反而变成硬失败。
func TestScriptConsoleAvailable(t *testing.T) {
	in := processor.Input{
		Content: "proxies: []\n",
		File:    map[string]any{"name": "c", "type": "mihomoConfig"},
		Options: map[string]any{},
	}
	code := `
console.log("脚本开始");
function main(config) {
    console.log("main 被调用");
    config.added = true;
    return config;
}`

	out, err := processor.RunInput(in, []processor.Operator{{
		Type: "Script Operator",
		Args: map[string]any{"content": code},
	}})
	if err != nil {
		t.Fatalf("console 不可用导致执行失败: %v", err)
	}
	if out.Content == in.Content {
		t.Fatalf("main 未生效，输出未变化:\n%s", out.Content)
	}
}

// 快捷脚本里也能用 console.log
func TestScriptConsoleInQuickForm(t *testing.T) {
	ps := []model.Proxy{mkNode("HK-01", nil)}
	ops := []processor.Operator{{
		Type: "Script Operator",
		Args: map[string]any{"content": `
console.log("节点名:", $server.name);
$server.tagged = true;
`},
	}}

	got, err := processor.Run(ps, ops)
	if err != nil {
		t.Fatalf("console 不可用导致执行失败: %v", err)
	}
	if got[0].Get("tagged") != true {
		t.Fatalf("console.log 之后脚本没继续执行: %v", got[0].ToMap())
	}
}
