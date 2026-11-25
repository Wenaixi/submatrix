package script_test

import (
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/converter/processor"
)

// 官方文件改写模式取证（sub-store.bundle.js offset 2544291）：
//
//	async function operator(input = [], targetPlatform, context) {
//	    if (input && (input.$files || input.$content)) {
//	        let { $content, $files, $options, $file } = input
//	        if (['mihomoConfig','mihomoProfile'].includes($file?.type)) {
//	            // 脚本体
//	            if (typeof main === 'function') {
//	                let config;
//	                if ($content) { config = ProxyUtils.yaml.safeLoad($content) }
//	                $content = ProxyUtils.yaml.safeDump(await main(config || {}))
//	            }
//	        } else { /* 脚本体 */ }
//	        return { $content, $files, $options, $file }
//	    }
//	}
//
// 也就是说脚本里写 main(config) 就能改写整个 mihomo 配置文件。
// 当前实现完全没有这条路径，脚本会被当成节点脚本执行，什么也改不了。
func TestScriptOperatorMihomoConfigMain(t *testing.T) {
	content := `proxies:
  - name: HK-01
    type: ss
    server: 1.2.3.4
    port: 443
rules:
  - DOMAIN,x.com,PROXY
`
	code := `
function main(config) {
    config.rules = config.rules || [];
    config.rules.unshift("DOMAIN,added.example.com,PROXY");
    return config;
}`

	in := processor.Input{
		Content: content,
		Files:   []string{content},
		File:    map[string]any{"name": "mihomo", "type": "mihomoConfig"},
		Options: map[string]any{},
	}
	out, err := processor.RunInput(in, []processor.Operator{{
		Type: "Script Operator",
		Args: map[string]any{"content": code},
	}})
	if err != nil {
		t.Fatalf("执行失败: %v", err)
	}
	if !strings.Contains(out.Content, "added.example.com") {
		t.Fatalf("main(config) 未生效，输出中缺少新增规则:\n%s", out.Content)
	}
	// 原规则必须保留
	if !strings.Contains(out.Content, "DOMAIN,x.com,PROXY") {
		t.Fatalf("原有规则被丢弃:\n%s", out.Content)
	}
}
