package proxies

import (
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// R8 check NEW-1（R5 建议拉取层补洗）：上游伪造 _state/skipped/_state_reason
// 必须在 FetchGroupProxies 总入口被清洗，本程序协议过滤命中时才重写本程序口径。
// 修复前：未命中协议过滤的节点原样带伪造键透出（可失败断言）。
func TestFetchGroupProxiesStripsForgedState(t *testing.T) {
	yamlText := "proxies:\n" +
		"  - name: forged-ss\n    type: ss\n    server: 1.1.1.1\n    port: 8388\n    cipher: aes-256-gcm\n    password: pass\n    skipped: true\n    _state: alive\n    _state_reason: forged-reason\n" +
		"  - name: real-http-filtered\n    type: http\n    server: 1.1.1.2\n    port: 80\n    _state: alive\n    _state_reason: forged-reason\n"

	grp := config.ResolvedGroupConfig{
		Name:             "sanitize-test",
		LocalContent:     yamlText,
		FilterProtocols:  []string{"http"},
	}

	res, err := FetchGroupProxies(grp)
	if err != nil {
		t.Fatalf("FetchGroupProxies 失败: %v", err)
	}
	nodes := res.Nodes
	if len(nodes) != 2 {
		t.Fatalf("应返回 2 个节点，实际 %d: %v", len(nodes), nodes)
	}
	byName := map[string]map[string]any{}
	for _, n := range nodes {
		name, _ := n["name"].(string)
		byName[name] = n
	}
	ss, ok := byName["forged-ss"]
	if !ok {
		t.Fatalf("缺 forged-ss 节点: %v", byName)
	}
	for _, k := range []string{"skipped", "_state", "_state_reason"} {
		if _, exists := ss[k]; exists {
			t.Fatalf("上游伪造键 %q 必须在拉取入口清洗，节点=%v", k, ss)
		}
	}
	httpNode, ok := byName["real-http-filtered"]
	if !ok {
		t.Fatalf("缺 real-http-filtered 节点: %v", byName)
	}
	if httpNode["skipped"] != true || httpNode["_state"] != "skipped" {
		t.Fatalf("本程序协议过滤应写入 skipped/_state=skipped，实际 %v", httpNode)
	}
	if reason, _ := httpNode["_state_reason"].(string); reason == "" || reason == "forged-reason" {
		t.Fatalf("本程序过滤原因应覆盖伪造值，实际 %q", reason)
	}
}
