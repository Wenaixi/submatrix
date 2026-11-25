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

// 函数式 operator(proxies, targetPlatform, context) 也要能拿到 $options
func TestFunctionFormOptionsAvailable(t *testing.T) {
	ps := []model.Proxy{mkNode("HK-01", nil)}
	ops := []processor.Operator{{
		Type: "Script Operator",
		Args: map[string]any{"content": `
function operator(proxies, targetPlatform, context) {
    proxies[0].sawPath = ($options && $options._req) ? $options._req.path : "none";
    return proxies;
}`},
	}}

	got, err := processor.Run(ps, ops)
	if err != nil {
		t.Fatalf("执行失败: %v", err)
	}
	if s, _ := got[0].Get("sawPath").(string); s == "" {
		t.Fatalf("$options 在函数式脚本里不可用: %v", got[0].ToMap())
	}
}
