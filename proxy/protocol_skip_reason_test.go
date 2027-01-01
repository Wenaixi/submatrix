package proxies

import (
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// TestProtocolSkipReasonCodeWritesFilterCode 锁定两条跳过分支都写统一原因码。
func TestProtocolSkipReasonCodeWritesFilterCode(t *testing.T) {
	t.Run("协议过滤", func(t *testing.T) {
		grp := config.ResolvedGroupConfig{Name: "reason-filter", FilterProtocols: []string{"http"}}
		node := map[string]any{"name": "h", "_state_reason_code": "region_filter"}
		markProtocolSkip(node, "http", grp)
		if node["skipped"] != true || node["_state"] != "skipped" {
			t.Fatalf("协议过滤应写 skipped 状态，实际 %v", node)
		}
		if got := node["_state_reason_code"]; got != "protocol_filter" {
			t.Fatalf("协议过滤原因码 = %v，期望 protocol_filter", got)
		}
	})

	t.Run("node-type 白名单", func(t *testing.T) {
		old := config.Current()
		t.Cleanup(func() { config.Store(old) })
		config.Store(&config.Config{NodeType: []string{"ss"}})
		grp := config.ResolvedGroupConfig{Name: "reason-node-type"}
		node := map[string]any{"name": "h"}
		markProtocolSkip(node, "http", grp)
		if node["skipped"] != true || node["_state"] != "skipped" {
			t.Fatalf("node-type 白名单跳过应写 skipped 状态，实际 %v", node)
		}
		if got := node["_state_reason_code"]; got != "protocol_filter" {
			t.Fatalf("node-type 白名单跳过原因码 = %v，期望 protocol_filter", got)
		}
	})
}

// TestFetchGroupProxiesLocalStripsForgedReasonCode 锁定本地入口先洗掉上游伪造码，
// 只有本程序协议过滤命中的节点才重新得到 protocol_filter。
func TestFetchGroupProxiesLocalStripsForgedReasonCode(t *testing.T) {
	yamlText := "proxies:\n" +
		"  - name: forged-ss\n    type: ss\n    server: 1.1.1.1\n    port: 8388\n    cipher: aes-256-gcm\n    password: pass\n" +
		"    skipped: true\n    _state: skipped\n    _state_reason: forged-reason\n    _state_reason_code: region_filter\n" +
		"  - name: filtered-http\n    type: http\n    server: 1.1.1.2\n    port: 80\n" +
		"    _state_reason_code: port_invalid\n"
	grp := config.ResolvedGroupConfig{
		Name:            "reason-local",
		LocalContent:    yamlText,
		FilterProtocols: []string{"http"},
	}
	res, err := FetchGroupProxies(grp)
	if err != nil {
		t.Fatalf("FetchGroupProxies 失败: %v", err)
	}
	byName := make(map[string]map[string]any, len(res.Nodes))
	for _, n := range res.Nodes {
		name, _ := n["name"].(string)
		byName[name] = n
	}
	forged, ok := byName["forged-ss"]
	if !ok {
		t.Fatalf("缺少 forged-ss 节点: %v", byName)
	}
	for _, key := range []string{"_state_reason_code", "_state", "_state_reason", "skipped"} {
		if _, exists := forged[key]; exists {
			t.Fatalf("组不匹配过滤时上游伪造键 %q 必须被删除，实际节点 %v", key, forged)
		}
	}
	filtered, ok := byName["filtered-http"]
	if !ok {
		t.Fatalf("缺少 filtered-http 节点: %v", byName)
	}
	if filtered["_state"] != "skipped" || filtered["skipped"] != true {
		t.Fatalf("协议过滤命中应写 skipped 状态，实际 %v", filtered)
	}
	if got := filtered["_state_reason_code"]; got != "protocol_filter" {
		t.Fatalf("协议过滤命中原因码 = %v，期望 protocol_filter", got)
	}
}

// TestFetchGroupProxiesRemoteStripsForgedReasonCode 锁定远程入口与本地同口径，
// 未命中过滤的远程节点不得残留上游伪造原因码。
func TestFetchGroupProxiesRemoteStripsForgedReasonCode(t *testing.T) {
	rawURL := "https://remote-reason.test/sub"
	body := "proxies:\n" +
		"  - name: forged-remote-ss\n    type: ss\n    server: 1.1.1.3\n    port: 8388\n    cipher: aes-256-gcm\n    password: pass\n" +
		"    skipped: true\n    _state: skipped\n    _state_reason: forged-reason\n    _state_reason_code: port_invalid\n"
	installFakeGroupFetcher(t, func(string, string, bool) ([]byte, error) {
		return []byte(body), nil
	})
	t.Cleanup(func() { clearSubStatsForTest([]string{CanonicalSourceKey(rawURL)}) })

	res, err := FetchGroupProxies(config.ResolvedGroupConfig{
		Name:            "reason-remote",
		URLs:            []string{rawURL},
		FilterProtocols: []string{"http"},
	})
	if err != nil {
		t.Fatalf("FetchGroupProxies 失败: %v", err)
	}
	if len(res.Nodes) != 1 {
		t.Fatalf("应返回 1 个节点，实际 %d: %v", len(res.Nodes), res.Nodes)
	}
	node := res.Nodes[0]
	for _, key := range []string{"_state_reason_code", "_state", "_state_reason", "skipped"} {
		if _, exists := node[key]; exists {
			t.Fatalf("远程节点未命中过滤时伪造键 %q 必须被删除，实际节点 %v", key, node)
		}
	}
}
