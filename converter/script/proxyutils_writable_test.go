package script_test

import (
	"testing"

	"github.com/Wenaixi/submatrix/converter/model"
	"github.com/Wenaixi/submatrix/converter/processor"
	_ "github.com/Wenaixi/submatrix/converter/script"
)

// ProxyUtils.yaml.safeLoad 返回的对象必须是真正的 JS 对象。
//
// 若返回 Go 的 map[string]any，goja 会包成只读视图，
// 脚本里对返回值的数组做 push/unshift/splice 会静默失效。
// 这是官方脚本最常见的写法（读配置 → 改数组 → 写回），
// 失效时用户看到的是「脚本执行成功但配置没变」。
func TestProxyUtilsSafeLoadReturnsWritable(t *testing.T) {
	ps := []model.Proxy{mkNode("HK-01", nil)}
	ops := []processor.Operator{{
		Type: "Script Operator",
		Args: map[string]any{"content": `
var cfg = ProxyUtils.yaml.safeLoad("rules:\n  - DOMAIN,a.example.com,PROXY\n");
cfg.rules.push("DOMAIN,b.example.com,PROXY");
$server.ruleCount = cfg.rules.length;
$server.lastRule = cfg.rules[1];
`},
	}}

	got, err := processor.Run(ps, ops)
	if err != nil {
		t.Fatalf("执行失败: %v", err)
	}
	if got[0].Get("ruleCount") != int64(2) && got[0].Get("ruleCount") != 2.0 && got[0].Get("ruleCount") != 2 {
		t.Fatalf("safeLoad 返回的数组只读，push 未生效: ruleCount = %v", got[0].Get("ruleCount"))
	}
	if s, _ := got[0].Get("lastRule").(string); s != "DOMAIN,b.example.com,PROXY" {
		t.Fatalf("push 后的元素取不到: %v", got[0].Get("lastRule"))
	}
}

// safeDump 也要能接受 JS 原生对象并正确序列化
func TestProxyUtilsSafeDumpAcceptsNativeObject(t *testing.T) {
	ps := []model.Proxy{mkNode("HK-01", nil)}
	ops := []processor.Operator{{
		Type: "Script Operator",
		Args: map[string]any{"content": `
var obj = {rules: ["a", "b"]};
obj.rules.unshift("z");
$server.dumped = ProxyUtils.yaml.safeDump(obj);
`},
	}}

	got, err := processor.Run(ps, ops)
	if err != nil {
		t.Fatalf("执行失败: %v", err)
	}
	s, _ := got[0].Get("dumped").(string)
	if s == "" {
		t.Fatal("safeDump 没返回内容")
	}
	// 序列化结果必须包含 unshift 进去的 z
	if !contains(s, "z") {
		t.Fatalf("unshift 未反映到序列化结果:\n%s", s)
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
