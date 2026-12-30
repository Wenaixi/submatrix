package save

import (
	"testing"

	"github.com/Wenaixi/submatrix/check"
)

// NodeState 收口回归：节点明细视图与落盘产物必须同口径。
//
// 历史上这里有三份独立的状态判定：
//   - check.isAliveResult：_state 优先，缺失回退 skipped:bool（真源）
//   - SaveGroup 分流：同上语义，但自己写一份
//   - buildNodeViewPayload：只认 _state，缺失直接当 alive（口径不同）
//
// 第三份让「只带 skipped:true、不带 _state」的节点在 all.yaml 里被排除、
// 在 nodes-view.json 里却被算作 alive。这条测试锁死「各处必须一致」。
//
// 先能红验证：把 buildNodeViewPayload 改回
// `state, _ := n["_state"].(string); if state == "" { state = "alive" }`，
// 第一条子用例立刻失败（只带 skipped:bool 的节点会被算成 alive）。
func TestNodeViewStateMatchesArtifactState(t *testing.T) {
	skippedOnly := map[string]any{"name": "SK1", "type": "ss", "skipped": true}

	// 判据同源：NodeState 必须把 skipped:bool 认成 skipped。
	if got := check.NodeState(skippedOnly); got != "skipped" {
		t.Fatalf("只带 skipped:bool 的节点应判 skipped，得到 %q", got)
	}

	// 视图按同一判据计数。
	payload := buildNodeViewPayload("g", []map[string]any{skippedOnly}, []int{0})
	if payload.Alive != 0 || payload.Skipped != 1 {
		t.Fatalf("只带 skipped:bool 的节点必须计入 skipped，"+
			"得到 alive=%d skipped=%d slow=%d", payload.Alive, payload.Skipped, payload.Slow)
	}

	// 三态各一条，保证不变式 total == alive + skipped + slow。
	mixed := []map[string]any{
		{"name": "A", "type": "ss"},
		{"name": "B", "type": "ss", "_state": "skipped", "_state_reason": "协议在过滤列表内"},
		{"name": "C", "type": "ss", "_state": "slow", "_state_reason": "速度不足"},
		{"name": "D", "type": "ss", "skipped": true},
	}
	p := buildNodeViewPayload("g", mixed, []int{0, 0, 0, 0})
	if p.Total != p.Alive+p.Skipped+p.Slow {
		t.Fatalf("不变式被破坏：total=%d alive=%d skipped=%d slow=%d",
			p.Total, p.Alive, p.Skipped, p.Slow)
	}
	if p.Alive != 1 || p.Skipped != 2 || p.Slow != 1 {
		t.Fatalf("三态计数错：alive=%d skipped=%d slow=%d（期望 1/2/1）",
			p.Alive, p.Skipped, p.Slow)
	}

	// 未知 _state 必须计入 skipped，不得凭空变成 alive。
	unknown := []map[string]any{{"name": "X", "type": "ss", "_state": "weird"}}
	pu := buildNodeViewPayload("g", unknown, []int{0})
	if pu.Alive != 0 || pu.Skipped != 1 {
		t.Fatalf("未知 _state 应计入 skipped，得到 alive=%d skipped=%d", pu.Alive, pu.Skipped)
	}
}
