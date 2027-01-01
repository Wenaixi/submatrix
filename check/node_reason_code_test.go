package check

import (
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// TestRegionFilteredWritesStructuredReasonCode 用真实 handleRegionFiltered
// 锁定地区过滤写 region_filter，并覆盖输入里已有的错误原因码。
func TestRegionFilteredWritesStructuredReasonCode(t *testing.T) {
	pc := NewProxyChecker(1, config.ResolvedGroupConfig{Name: "reason-region"})
	pc.resultChan = make(chan Result, 4)
	job := &ProxyJob{Result: Result{Proxy: map[string]any{
		"name":               "region-node",
		"_state_reason_code": "protocol_filter",
	}}}
	pc.handleRegionFiltered(job)
	select {
	case r := <-pc.resultChan:
		if r.Proxy["_state"] != "skipped" {
			t.Fatalf("地区过滤应写 _state=skipped，实际 %v", r.Proxy)
		}
		if got := r.Proxy["_state_reason_code"]; got != "region_filter" {
			t.Fatalf("地区过滤原因码 = %v，期望 region_filter", got)
		}
		if reason, _ := r.Proxy["_state_reason"].(string); reason == "" {
			t.Fatalf("地区过滤应保留可读原因，实际 %v", r.Proxy)
		}
	default:
		t.Fatal("地区过滤节点必须进入 resultChan")
	}
}

// TestInboundForgedReasonCodeIsRemoved 锁定入站总闸：未过滤节点上的伪造码与状态
// 全部清除，协议命中时由本程序重写 protocol_filter。
func TestInboundForgedReasonCodeIsRemoved(t *testing.T) {
	forged := map[string]any{
		"name":               "forged",
		"_state_reason_code": "region_filter",
		"_state":             "skipped",
		"_state_reason":      "地区不在允许列表内",
		"skipped":            true,
	}
	sanitizeInboundStateToken(forged, false, "")
	for _, key := range []string{"_state_reason_code", "_state", "_state_reason", "skipped"} {
		if _, exists := forged[key]; exists {
			t.Fatalf("未过滤节点的内部状态键 %q 必须清除，实际 %v", key, forged)
		}
	}

	filtered := map[string]any{
		"name":               "filtered",
		"_state_reason_code": "region_filter",
		"_state":             "skipped",
		"_state_reason":      "地区不在允许列表内",
		"skipped":            true,
	}
	sanitizeInboundStateToken(filtered, true, "")
	if filtered["_state"] != "skipped" || filtered["skipped"] != true {
		t.Fatalf("协议过滤命中应重写 skipped 状态，实际 %v", filtered)
	}
	if got := filtered["_state_reason_code"]; got != "protocol_filter" {
		t.Fatalf("协议过滤原因码 = %v，期望 protocol_filter", got)
	}
	if reason, _ := filtered["_state_reason"].(string); reason == "" {
		t.Fatalf("协议过滤应写可读原因，实际 %v", filtered)
	}
}

// TestHistoryPoolProtocolSkipWritesStructuredReasonCode 锁定历史池补入节点
// 命中本轮协议过滤时写 protocol_filter，未命中的节点不带原因码。
func TestHistoryPoolProtocolSkipWritesStructuredReasonCode(t *testing.T) {
	grp := config.ResolvedGroupConfig{Name: "history-reason", FilterProtocols: []string{"http"}}
	history := []map[string]any{
		{"name": "h-http", "type": "http", "server": "10.0.0.1", "port": 80},
		{"name": "h-ss", "type": "ss", "server": "10.0.0.2", "port": 8388},
	}
	merged := mergeHistoryPoolWithGroup(nil, history, grp)
	byName := make(map[string]map[string]any, len(merged))
	for _, n := range merged {
		name, _ := n["name"].(string)
		byName[name] = n
	}
	httpNode, ok := byName["h-http"]
	if !ok {
		t.Fatalf("历史 http 节点未并入: %v", byName)
	}
	if httpNode["skipped"] != true || httpNode["_state"] != "skipped" {
		t.Fatalf("历史节点命中协议过滤应写 skipped 状态，实际 %v", httpNode)
	}
	if got := httpNode["_state_reason_code"]; got != "protocol_filter" {
		t.Fatalf("历史池协议过滤原因码 = %v，期望 protocol_filter", got)
	}
	ssNode, ok := byName["h-ss"]
	if !ok {
		t.Fatalf("历史 ss 节点未并入: %v", byName)
	}
	for _, key := range []string{"_state_reason_code", "_state", "skipped"} {
		if _, exists := ssNode[key]; exists {
			t.Fatalf("未命中协议过滤的历史节点不应带 %q，实际 %v", key, ssNode)
		}
	}
}

// TestLoadGroupHistoryClearsStaleReasonCode 锁定历史池载入时与三键一起清掉旧原因码，
// 避免上一轮的过期分类流入新一轮。
func TestLoadGroupHistoryClearsStaleReasonCode(t *testing.T) {
	writeHistoryFixture(t, "reason-history", `proxies:
- name: HK-hy2-01
  raw_name: HK-hy2-01
  type: hysteria2
  server: 1.1.1.1
  port: 443
  history_score: 12
  _state: skipped
  _state_reason: 协议命中过滤
  _state_reason_code: region_filter
  skipped: true
`)
	got := loadGroupHistory("reason-history")
	if len(got) != 1 {
		t.Fatalf("应读到 1 个历史节点，实际 %d", len(got))
	}
	for _, key := range []string{"_state_reason_code", "_state", "_state_reason", "skipped"} {
		if _, exists := got[0][key]; exists {
			t.Fatalf("历史池载入必须清除内部键 %q，实际 %v", key, got[0])
		}
	}
}
