package proxies

import (
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// TestFetchGroupProxiesRespectsGlobalNodeType 回归 proxyconf-11：
// 全局 node-type 是协议白名单，未列出的协议只标记 skipped（保留在 all-raw），
// 不得静默当作正常节点继续检测。
func TestFetchGroupProxiesRespectsGlobalNodeType(t *testing.T) {
	withGlobalOpts(t, config.Config{NodeType: []string{"ss"}})
	grp := config.ResolvedGroupConfig{
		Name: "node-type-g",
		LocalContent: "proxies:\n" +
			"  - name: ss-keep\n    type: ss\n    server: 10.0.0.1\n    port: 443\n    cipher: aes-256-gcm\n    password: p\n" +
			"  - name: http-skip\n    type: http\n    server: 10.0.0.2\n    port: 8080\n",
	}

	res, err := FetchGroupProxies(grp)
	if err != nil {
		t.Fatalf("FetchGroupProxies 失败: %v", err)
	}
	nodes := res.Nodes
	byName := make(map[string]map[string]any, len(nodes))
	for _, n := range nodes {
		if name, ok := n["name"].(string); ok {
			byName[name] = n
		}
	}

	if n := byName["ss-keep"]; n == nil {
		t.Fatal("白名单内协议节点丢失")
	} else if n["_state"] != nil {
		t.Fatalf("白名单内协议不应被标记跳过: %v", n["_state"])
	}

	n := byName["http-skip"]
	if n == nil {
		t.Fatal("白名单外协议不得被丢弃（应保留在 all-raw）")
	}
	if n["_state"] != "skipped" {
		t.Fatalf("白名单外协议应标记 skipped，实际 %v", n["_state"])
	}
}
