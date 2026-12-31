package check

import (
	"context"
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// TestHistoryFailureDeductsAndRecyclesThroughSanitize 锁定历史来源判定不再靠 sub_url：
// 普通订阅 URL（https://...）载入的历史节点，经入站清洗后仍须被识别为历史节点，
// 测活失败时扣 2 分并回收到 historyChan。
// 先能红：清洗删掉可信令牌后，旧实现按 sub_url 猜历史来源，https 节点被判成新鲜节点，
// alive_fail 直接 return，既不扣分也不回收，历史池衰减与续命对普通组失效。
func TestHistoryFailureDeductsAndRecyclesThroughSanitize(t *testing.T) {
	pc := &ProxyChecker{
		trustedHistoryToken: "tok-history",
		historyChan:         make(chan map[string]any, 4),
	}
	node := map[string]any{
		"name": "old-node", "type": "vless", "server": "1.2.3.4", "port": 443,
		"sub_url": "https://example.com/sub", "history_score": 10, "raw_name": "old-raw",
		trustedHistoryKey: pc.trustedHistoryToken,
	}
	pc.sanitizeInbound(node, false)
	pc.scoreAndRecycle(node, "alive_fail", 0, nil)

	select {
	case got := <-pc.historyChan:
		if score, _ := got["history_score"].(int); score != 8 {
			t.Errorf("历史分 10 测活失败应扣 2 得 8，实际 %v", got["history_score"])
		}
		if _, exists := got[trustedHistoryKey]; exists {
			t.Errorf("可信令牌不得进入回收池")
		}
		if _, exists := got["_history_source"]; exists {
			t.Errorf("历史来源凭据必须在打分入口被消费，不得残留")
		}
	default:
		t.Fatal("历史节点测活失败应扣分并回历史池；普通 https 订阅 URL 的历史节点被当成新鲜节点丢弃")
	}
}

// TestHistoryUntestedKeepsScoreAndRecycles 锁定 untested 历史节点保留原分并回池：
// 取消、未获名额、地区过滤都走 untested，历史分不能被增也不能被丢。
// 先能红：旧实现按 sub_url 识别不到历史来源，untested 直接 return，节点从历史池消失。
func TestHistoryUntestedKeepsScoreAndRecycles(t *testing.T) {
	pc := &ProxyChecker{
		trustedHistoryToken: "tok-history",
		historyChan:         make(chan map[string]any, 4),
	}
	node := map[string]any{
		"name": "old-node", "type": "vless", "server": "1.2.3.4", "port": 443,
		"sub_url": "https://example.com/sub", "history_score": 12, "raw_name": "old-raw",
		trustedHistoryKey: pc.trustedHistoryToken,
	}
	pc.sanitizeInbound(node, false)
	pc.scoreAndRecycle(node, "untested", 0, nil)

	select {
	case got := <-pc.historyChan:
		if score, _ := got["history_score"].(int); score != 12 {
			t.Errorf("untested 历史节点应保留原分 12，实际 %v", got["history_score"])
		}
	default:
		t.Fatal("untested 历史节点应保留原分并回历史池")
	}
}

// TestForgedHistorySourceDoesNotSurviveSanitize 锁定新增来源凭据的防腐：
// 订阅源自带的 `_history_source` 必须在入站清洗时删除（无论值是什么），
// 否则新鲜节点可伪装成历史节点换取失败后仍留池。此处用字面量键名，
// 使测试在实现改动前也能编译（并因缺少清洗而报红）。
func TestForgedHistorySourceDoesNotSurviveSanitize(t *testing.T) {
	const forgedKey = "_history_source"
	pc := &ProxyChecker{trustedHistoryToken: "tok-history"}
	node := map[string]any{
		"name": "forged", "type": "vless", "server": "1.2.3.4", "port": 443,
		"sub_url": "https://example.com/sub", "history_score": 20, "raw_name": "fake",
		forgedKey: "tok-history",
	}
	pc.sanitizeInbound(node, false)
	if _, exists := node[forgedKey]; exists {
		t.Fatal("订阅源自带的 _history_source 必须在入站清洗时删除")
	}
	if _, exists := node["history_score"]; exists {
		t.Fatal("没有可信历史令牌的节点不得保留 history_score")
	}
}

// TestProtocolFilteredSkippedDoesNotInflateHistoryScore 锁定协议过滤命中不是检测成功：
// 历史节点的分数应原样保留（untested），新鲜过滤节点尚未测过，不应进入历史池。
// 先能红：旧实现按 success 打分，历史节点每轮 +1，新鲜过滤节点也带 11 分入池。
func TestProtocolFilteredSkippedDoesNotInflateHistoryScore(t *testing.T) {
	if config.Current() == nil {
		config.Store(&config.Config{})
	}
	grp := config.ResolvedGroupConfig{Name: "gfilter", FilterProtocols: []string{"vless"}}
	pc := NewProxyChecker(2, grp)
	pc.pt = NewProgressTracker(2)
	pc.resultChan = make(chan Result, 10)
	pc.historyChan = make(chan map[string]any, 10)
	pc.aliveChan = make(chan *ProxyJob, 10)

	history := []map[string]any{{
		"name": "old-vless", "type": "vless", "server": "1.1.1.1", "port": 443,
		"history_score": 12, "raw_name": "old-raw", "sub_url": "https://example.com/sub",
	}}
	merged := mergeHistoryPoolWithGroupToken(nil, history, grp, pc.trustedHistoryToken)
	fresh := map[string]any{
		"name": "fresh-vless", "type": "vless", "server": "2.2.2.2", "port": 443,
		"sub_url": "https://example.com/sub",
	}
	proxies := append(merged, fresh)

	pc.distributeJobs(proxies, context.Background())

	recycled := map[string]map[string]any{}
	for len(pc.historyChan) > 0 {
		n := <-pc.historyChan
		if name, _ := n["name"].(string); name != "" {
			recycled[name] = n
		}
	}
	hist, ok := recycled["old-vless"]
	if !ok {
		t.Fatal("协议过滤命中的历史节点应保留原分并回历史池")
	}
	if score, _ := hist["history_score"].(int); score != 12 {
		t.Errorf("协议过滤命中不是检测成功，历史分 12 不得 +1，实际 %v", hist["history_score"])
	}
	if _, ok := recycled["fresh-vless"]; ok {
		t.Fatal("尚未测过的新鲜过滤节点不应进入历史池")
	}
}