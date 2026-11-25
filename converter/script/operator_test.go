package script_test

import (
	"testing"

	"github.com/Wenaixi/submatrix/converter/model"
	"github.com/Wenaixi/submatrix/converter/processor"
	_ "github.com/Wenaixi/submatrix/converter/script"
)

func mkNode(name string, extra map[string]any) model.Proxy {
	m := map[string]any{"name": name, "type": "ss", "server": "1.2.3.4", "port": 443}
	for k, v := range extra {
		m[k] = v
	}
	return model.Normalize(m)
}

// 快捷脚本：每个节点执行脚本，用 $server 改字段
func TestScriptOperatorQuickForm(t *testing.T) {
	ps := []model.Proxy{
		mkNode("HK-01", map[string]any{"udp": false}),
		mkNode("US-01", map[string]any{"udp": false}),
	}
	ops := []processor.Operator{{
		Type: "Script Operator",
		Args: map[string]any{"content": `$server.udp = true;`},
	}}

	got, err := processor.Run(ps, ops)
	if err != nil {
		t.Fatalf("执行失败: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("节点数 = %d, want 2", len(got))
	}
	for i, p := range got {
		if p.Get("udp") != true {
			t.Fatalf("节点 %d 的 udp 未被脚本改成 true: %v", i, p.ToMap())
		}
	}
}

// 快捷脚本可以按条件改名
func TestScriptOperatorQuickFormRename(t *testing.T) {
	ps := []model.Proxy{mkNode("HK-01", nil), mkNode("US-01", nil)}
	ops := []processor.Operator{{
		Type: "Script Operator",
		Args: map[string]any{"content": `
if ($server.name.indexOf("HK") === 0) { $server.name = "香港" + $server.name; }
`},
	}}

	got, _ := processor.Run(ps, ops)
	if got[0].Name() != "香港HK-01" {
		t.Fatalf("名称 = %q, want 香港HK-01", got[0].Name())
	}
	if got[1].Name() != "US-01" {
		t.Fatalf("非 HK 节点不应被改名: %q", got[1].Name())
	}
}

// 函数式脚本：operator() 过滤整批
func TestScriptOperatorFunctionForm(t *testing.T) {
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

// $arguments 能传进脚本
func TestScriptOperatorArguments(t *testing.T) {
	ps := []model.Proxy{mkNode("HK-01", nil)}
	ops := []processor.Operator{{
		Type: "Script Operator",
		Args: map[string]any{"content": `$server.name = $arguments.suffix + "-" + $server.name;`, "suffix": "A"},
	}}

	got, _ := processor.Run(ps, ops)
	if got[0].Name() != "A-HK-01" {
		t.Fatalf("名称 = %q, want A-HK-01", got[0].Name())
	}
}

// 脚本抛错时节点按原样保留，不让整条链路失败
func TestScriptOperatorErrorTolerated(t *testing.T) {
	ps := []model.Proxy{mkNode("HK-01", nil)}
	ops := []processor.Operator{{
		Type: "Script Operator",
		Args: map[string]any{"content": `throw new Error("故意抛错");`},
	}}

	got, err := processor.Run(ps, ops)
	if err != nil {
		t.Fatalf("脚本抛错不应让 Run 失败: %v", err)
	}
	if len(got) != 1 || got[0].Name() != "HK-01" {
		t.Fatalf("节点应原样保留: %v", got[0].ToMap())
	}
}

// mode=link 的覆写算子必须原样透传（由 filegen 处理，不能在节点层消费）
func TestScriptOperatorLinkModePassesThrough(t *testing.T) {
	ps := []model.Proxy{mkNode("HK-01", nil)}
	ops := []processor.Operator{{
		Type: "Script Operator",
		Args: map[string]any{"content": "http://127.0.0.1:8199/sub/meta-rules.yaml", "mode": "link"},
	}}

	got, err := processor.Run(ps, ops)
	if err != nil {
		t.Fatalf("执行失败: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("link 模式应透传 1 个节点，实际 %d", len(got))
	}
}
