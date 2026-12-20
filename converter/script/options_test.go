package script_test

import (
	"testing"

	"github.com/Wenaixi/submatrix/converter/model"
	"github.com/Wenaixi/submatrix/converter/processor"
	_ "github.com/Wenaixi/submatrix/converter/script"
)

// 官方 $options 不是空对象，含真实请求上下文（bundle offset 3038655）：
//
//	$options = { _req: { method, url, path, query, params, headers,
//	                     body, socket: { remoteAddress } } }
//
// 真实脚本会读 $options._req.headers 做条件判断（按 UA 输出不同配置）。
// 文件改写模式下这条路径必须可用。
func TestFileModeOptionsReq(t *testing.T) {
	in := processor.Input{
		Content: "rules:\n  - DOMAIN,a.example.com,PROXY\n",
		File:    map[string]any{"name": "c", "type": "mihomoConfig"},
		Options: map[string]any{
			"_req": map[string]any{
				"method":  "GET",
				"path":    "/download/c",
				"headers": map[string]any{"user-agent": "ClashMeta"},
			},
		},
	}

	code := `
function main(config) {
    var ua = ($options && $options._req && $options._req.headers)
        ? $options._req.headers["user-agent"] : "";
    config.rules.push("DOMAIN,ua-" + ua + ".example.com,PROXY");
    return config;
}`

	out, err := processor.RunInput(in, []processor.Operator{{
		Type: "Script Operator",
		Args: map[string]any{"content": code},
	}})
	if err != nil {
		t.Fatalf("执行失败: %v", err)
	}
	if !contains(out.Content, "ua-ClashMeta.example.com") {
		t.Fatalf("$options._req 未传入脚本:\n%s", out.Content)
	}
}

// TestOptionsIsObjectInBothForms 锁定两种脚本形态的 $options 都不是 null。
//
// 官方在两种形态都注入 $options。快捷脚本此前传 nil（goja 里即 JS null），
// 脚本读 $options._req 直接抛 TypeError，被 runQuickForm 吞掉后节点原样保留。
// 节点处理路径没有真实请求上下文可注入，_req 的具体值只在文件改写模式存在
// （见 TestFileModeOptionsReq）；这里断言 null 与对象的区别，正是「读属性是否抛错」。
func TestOptionsIsObjectInBothForms(t *testing.T) {
	check := func(t *testing.T, got []model.Proxy) {
		t.Helper()
		if s, _ := got[0].Get("sawOptions").(string); s != "object" {
			t.Fatalf("$options 应为对象，实际 %q（null 会让 $options._req 抛错）", s)
		}
	}
	t.Run("快捷脚本", func(t *testing.T) {
		ps := []model.Proxy{mkNode("HK-01", nil)}
		ops := []processor.Operator{{
			Type: "Script Operator",
			Args: map[string]any{"content": `$server.sawOptions = ($options === null) ? "null" : typeof $options;`},
		}}
		got, err := processor.Run(ps, ops)
		if err != nil {
			t.Fatalf("执行失败: %v", err)
		}
		check(t, got)
	})
	t.Run("函数式", func(t *testing.T) {
		ps := []model.Proxy{mkNode("HK-01", nil)}
		ops := []processor.Operator{{
			Type: "Script Operator",
			Args: map[string]any{"content": `
function operator(proxies, targetPlatform, context) {
    proxies[0].sawOptions = ($options === null) ? "null" : typeof $options;
    return proxies;
}`},
		}}
		got, err := processor.Run(ps, ops)
		if err != nil {
			t.Fatalf("执行失败: %v", err)
		}
		check(t, got)
	})
}
