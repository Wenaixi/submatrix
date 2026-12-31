package check

import (
	"fmt"
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// TestMergeHistoryPoolCurrentInheritsScore 锁定同指纹时本轮节点继承历史分：
// 仍在订阅源里的活跃节点每轮都会被 current 覆盖，如果不继承 history_score，
// 它每轮都从 10 重新起算，跨轮累计与衰减形同失效。
// 先能红：旧实现同 key 历史节点直接 continue 丢弃，current 没有 history_score 与令牌。
func TestMergeHistoryPoolCurrentInheritsScore(t *testing.T) {
	pc := &ProxyChecker{
		trustedHistoryToken: "tok-inherit",
		historyChan:         make(chan map[string]any, 4),
	}
	grp := config.ResolvedGroupConfig{Name: "ginherit"}
	current := []map[string]any{{
		"name": "fresh-1", "type": "ss", "server": "1.1.1.1", "port": 443,
		"cipher": "aes-128-gcm", "password": "pw", "sub_url": "https://example.com/sub",
	}}
	history := []map[string]any{{
		"name": "stale-1", "type": "ss", "server": "1.1.1.1", "port": 443,
		"cipher": "aes-128-gcm", "password": "pw", "sub_url": "https://example.com/sub",
		"history_score": 12, "raw_name": "old-raw",
	}}

	merged := mergeHistoryPoolWithGroupToken(current, history, grp, pc.trustedHistoryToken)
	if len(merged) != 1 {
		t.Fatalf("同指纹只应保留 1 个节点，实际 %d", len(merged))
	}
	fresh := merged[0]
	if fresh["name"] != "fresh-1" {
		t.Fatalf("同指纹应保留本轮节点名 fresh-1，实际 %v", fresh["name"])
	}
	if got, _ := historyScoreValue(fresh); got != 12 {
		t.Fatalf("同指纹本轮节点应继承历史分 12，实际 %v（未继承时后续只从 10 起算）", fresh["history_score"])
	}
	if v, _ := fresh[trustedHistoryKey].(string); v != pc.trustedHistoryToken {
		t.Fatalf("继承历史分须打本实例可信令牌，实际 %v", fresh[trustedHistoryKey])
	}

	pc.sanitizeInbound(fresh, false)
	pc.scoreAndRecycle(fresh, "success", 0, nil)
	select {
	case got := <-pc.historyChan:
		if score, _ := got["history_score"].(int); score != 13 {
			t.Errorf("继承 12 分后本轮成功应累计到 13，实际 %v", got["history_score"])
		}
		if name, _ := got["name"].(string); name != "fresh-1" {
			t.Errorf("继承历史分不得改写本轮节点名，实际 %v", got["name"])
		}
	default:
		t.Fatal("继承历史分后本轮成功应回收到历史池")
	}
}

// TestMergeHistoryPoolCurrentInheritsScoreThenFailureRecycles 锁定反向：
// 继承分后本轮测活失败，必须扣 2 分（12→10）并回收到历史池。
// 先能红：旧实现 current 无分无令牌，alive_fail 直接 return，回收通道为空。
func TestMergeHistoryPoolCurrentInheritsScoreThenFailureRecycles(t *testing.T) {
	pc := &ProxyChecker{
		trustedHistoryToken: "tok-inherit",
		historyChan:         make(chan map[string]any, 4),
	}
	grp := config.ResolvedGroupConfig{Name: "ginherit"}
	current := []map[string]any{{
		"name": "fresh-1", "type": "ss", "server": "1.1.1.1", "port": 443,
		"cipher": "aes-128-gcm", "password": "pw", "sub_url": "https://example.com/sub",
	}}
	history := []map[string]any{{
		"name": "stale-1", "type": "ss", "server": "1.1.1.1", "port": 443,
		"cipher": "aes-128-gcm", "password": "pw", "sub_url": "https://example.com/sub",
		"history_score": 12, "raw_name": "old-raw",
	}}

	merged := mergeHistoryPoolWithGroupToken(current, history, grp, pc.trustedHistoryToken)
	pc.sanitizeInbound(merged[0], false)
	pc.scoreAndRecycle(merged[0], "alive_fail", 0, nil)

	select {
	case got := <-pc.historyChan:
		if score, _ := got["history_score"].(int); score != 10 {
			t.Errorf("继承 12 分后测活失败应扣 2 得 10，实际 %v", got["history_score"])
		}
	default:
		t.Fatal("同指纹本轮节点测活失败应扣分并回历史池；旧实现 current 不带分被当成新鲜节点丢弃")
	}
}

// TestMergeHistoryPoolCurrentInheritsScoreUntestedKeepsScore 锁定取消/未测路径：
// 继承到 12 分后本轮 untested，分数既不能丢也不能变，节点应仍回历史池。
// 先能红：旧实现 current 无分无令牌，untested 直接 return，回收通道为空。
func TestMergeHistoryPoolCurrentInheritsScoreUntestedKeepsScore(t *testing.T) {
	pc := &ProxyChecker{
		trustedHistoryToken: "tok-inherit",
		historyChan:         make(chan map[string]any, 4),
	}
	grp := config.ResolvedGroupConfig{Name: "ginherit"}
	current := []map[string]any{{
		"name": "fresh-1", "type": "ss", "server": "1.1.1.1", "port": 443,
		"cipher": "aes-128-gcm", "password": "pw", "sub_url": "https://example.com/sub",
	}}
	history := []map[string]any{{
		"name": "stale-1", "type": "ss", "server": "1.1.1.1", "port": 443,
		"cipher": "aes-128-gcm", "password": "pw", "sub_url": "https://example.com/sub",
		"history_score": 12,
	}}

	merged := mergeHistoryPoolWithGroupToken(current, history, grp, pc.trustedHistoryToken)
	pc.sanitizeInbound(merged[0], false)
	pc.scoreAndRecycle(merged[0], "untested", 0, nil)
	select {
	case got := <-pc.historyChan:
		if score, _ := got["history_score"].(int); score != 12 {
			t.Errorf("继承 12 分后本轮 untested 应保留 12，实际 %v", got["history_score"])
		}
	default:
		t.Fatal("继承历史分后本轮 untested 应保留原分并回历史池")
	}
}

// TestMergeHistoryPoolInheritOnlyPositiveScore 锁定继承判据：
// 历史分 0（loadGroupHistory 把非法值归一成的结果）与负数都不是可继承的健康分，
// 不得覆盖本轮节点默认的 10 分起点，也不得给它打可信令牌。
// 先能红：只判 historyScoreValue 的 ok 会把 0 与负数当有效分继承。
func TestMergeHistoryPoolInheritOnlyPositiveScore(t *testing.T) {
	for _, score := range []any{0, -3, "not-a-number"} {
		t.Run(fmtScoreCase(score), func(t *testing.T) {
			pc := &ProxyChecker{trustedHistoryToken: "tok-inherit"}
			grp := config.ResolvedGroupConfig{Name: "ginherit"}
			current := []map[string]any{{
				"name": "fresh-1", "type": "ss", "server": "1.1.1.1", "port": 443,
				"cipher": "aes-128-gcm", "password": "pw",
			}}
			history := []map[string]any{{
				"name": "stale-1", "type": "ss", "server": "1.1.1.1", "port": 443,
				"cipher": "aes-128-gcm", "password": "pw", "history_score": score,
			}}
			merged := mergeHistoryPoolWithGroupToken(current, history, grp, pc.trustedHistoryToken)
			if _, exists := merged[0]["history_score"]; exists {
				t.Errorf("历史分 %v 不可继承，current 不应被写上 history_score，实际 %v", score, merged[0]["history_score"])
			}
			if _, exists := merged[0][trustedHistoryKey]; exists {
				t.Errorf("历史分 %v 不可继承，current 不应被打可信令牌", score)
			}
		})
	}
}

// TestMergeHistoryPoolInheritClampsScoreToMax 锁定继承上限：
// 手工改过的历史文件可能写出超过评分上限的分，继承时必须夹到 20（与评分上限同口径）。
// 先能红：不夹取会把 9999 原样写进 current，清洗后 untested 仍保留越界分数。
func TestMergeHistoryPoolInheritClampsScoreToMax(t *testing.T) {
	pc := &ProxyChecker{trustedHistoryToken: "tok-inherit"}
	grp := config.ResolvedGroupConfig{Name: "ginherit"}
	current := []map[string]any{{
		"name": "fresh-1", "type": "ss", "server": "1.1.1.1", "port": 443,
		"cipher": "aes-128-gcm", "password": "pw",
	}}
	history := []map[string]any{{
		"name": "stale-1", "type": "ss", "server": "1.1.1.1", "port": 443,
		"cipher": "aes-128-gcm", "password": "pw", "history_score": 9999,
	}}
	merged := mergeHistoryPoolWithGroupToken(current, history, grp, pc.trustedHistoryToken)
	if got, _ := historyScoreValue(merged[0]); got != 20 {
		t.Errorf("继承的历史分 9999 应夹到评分上限 20，实际 %v", merged[0]["history_score"])
	}
}

// TestMergeHistoryPoolHistoryDuplicatesAreNotInherited 锁定历史池内部重复 key 的口径：
// 两条同指纹历史节点都不在本轮订阅源里时，只补入首条且不得被后一条当作 current 覆盖分数。
// 旧实现 seen 是占位集合，首条入池、次条跳过——行为正确；
// 若 seen 改存节点指针后把历史已补入的节点当 current，次条会改写首条的历史分与令牌。
func TestMergeHistoryPoolHistoryDuplicatesAreNotInherited(t *testing.T) {
	pc := &ProxyChecker{trustedHistoryToken: "tok-inherit"}
	grp := config.ResolvedGroupConfig{Name: "ginherit"}
	history := []map[string]any{
		{"name": "hist-a", "type": "ss", "server": "1.1.1.1", "port": 443, "cipher": "aes-128-gcm", "password": "pw", "history_score": 12},
		{"name": "hist-b", "type": "ss", "server": "1.1.1.1", "port": 443, "cipher": "aes-128-gcm", "password": "pw", "history_score": 18},
	}
	merged := mergeHistoryPoolWithGroupToken(nil, history, grp, pc.trustedHistoryToken)
	if len(merged) != 1 {
		t.Fatalf("历史池内部同指纹只应补入 1 条，实际 %d", len(merged))
	}
	if merged[0]["name"] != "hist-a" {
		t.Errorf("同指纹应保留首条历史节点 hist-a，实际 %v", merged[0]["name"])
	}
	if got, _ := historyScoreValue(merged[0]); got != 12 {
		t.Errorf("首条历史分 12 不应被重复条目改写，实际 %v", merged[0]["history_score"])
	}
}

func fmtScoreCase(v any) string {
	switch x := v.(type) {
	case string:
		return "非数值" + x
	default:
		return fmt.Sprintf("%v", x)
	}
}

// TestMergeHistoryPoolInheritRejectsForgedCurrentFields 锁定安全边界：
// 本轮节点自带的伪造 history_score 与 raw_name 不得借继承通道存活；
// 合法历史分以本地历史池为准，原始名由本轮命名链重新捕获。
// 先能红：旧实现不做继承，current 伪造分 20 在合并结果中原样存在（后续被清洗删成默认 10）。
func TestMergeHistoryPoolInheritRejectsForgedCurrentFields(t *testing.T) {
	pc := &ProxyChecker{
		trustedHistoryToken: "tok-inherit",
		historyChan:         make(chan map[string]any, 4),
	}
	grp := config.ResolvedGroupConfig{Name: "ginherit"}
	current := []map[string]any{{
		"name": "fresh-1", "type": "ss", "server": "1.1.1.1", "port": 443,
		"cipher": "aes-128-gcm", "password": "pw", "sub_url": "https://example.com/sub",
		"history_score": 20, "raw_name": "evil",
	}}
	history := []map[string]any{{
		"name": "stale-1", "type": "ss", "server": "1.1.1.1", "port": 443,
		"cipher": "aes-128-gcm", "password": "pw", "sub_url": "https://example.com/sub",
		"history_score": 12,
	}}

	merged := mergeHistoryPoolWithGroupToken(current, history, grp, pc.trustedHistoryToken)
	if got, _ := historyScoreValue(merged[0]); got != 12 {
		t.Fatalf("伪造分 20 应被本地历史分 12 覆盖，实际 %v", merged[0]["history_score"])
	}
	if _, exists := merged[0]["raw_name"]; exists {
		t.Fatalf("本轮节点自带的 raw_name 不得借可信通道保留，实际 %v", merged[0]["raw_name"])
	}

	pc.sanitizeInbound(merged[0], false)
	pc.scoreAndRecycle(merged[0], "success", 0, nil)
	select {
	case got := <-pc.historyChan:
		if score, _ := got["history_score"].(int); score != 13 {
			t.Errorf("以本地历史分 12 起算成功应为 13，实际 %v", got["history_score"])
		}
		// 本用例绕过了命名链（updateProxyName 会在成功路径按本轮名重新捕获 raw_name），
		// 此处只断言伪造值 "evil" 不存活，允许缺失或已被本轮名替换。
		if raw, exists := got["raw_name"]; exists && raw != "fresh-1" {
			t.Errorf("伪造 raw_name 不应存活到回收池，实际 %v", got["raw_name"])
		}
		if _, exists := got[trustedHistoryKey]; exists {
			t.Errorf("可信令牌不得进入回收池")
		}
		if _, exists := got[historySourceKey]; exists {
			t.Errorf("历史来源凭据必须在打分入口被消费")
		}
	default:
		t.Fatal("继承历史分后成功应回收到历史池")
	}
}
