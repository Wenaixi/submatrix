package check

import "testing"

// TestCountAliveExcludesSlowSkippedAndRegionFiltered 锁定「可用节点数」的唯一口径：
// results 同时含 alive、slow、skipped(_state)、skipped(bool) 与地区过滤节点时只数 alive。
// 若实现退回 len(results)，本断言立即失败（混合输入共 5 条，期望 1）。
func TestCountAliveExcludesSlowSkippedAndRegionFiltered(t *testing.T) {
	results := []Result{
		{Proxy: map[string]any{"name": "alive-1", "type": "vless"}},
		{Proxy: map[string]any{"name": "slow-1", "type": "vless", "_state": "slow", "_state_reason": "速度低于门槛"}},
		{Proxy: map[string]any{"name": "skipped-state", "type": "vless", "_state": "skipped", "_state_reason": "协议 vless 在过滤列表内"}},
		{Proxy: map[string]any{"name": "skipped-bool", "type": "vless", "skipped": true}},
		{Proxy: map[string]any{"name": "region-filtered", "type": "vless", "_state": "skipped", "_state_reason": "地区不在允许列表内"}},
	}
	if got := CountAlive(results); got != 1 {
		t.Fatalf("CountAlive=%d，期望 1（只有 alive-1 算可用）", got)
	}
	if got := CountAlive(nil); got != 0 {
		t.Fatalf("空结果集 CountAlive=%d，期望 0", got)
	}
	if got := CountAlive([]Result{{}}); got != 0 {
		t.Fatalf("Proxy 为 nil 时 CountAlive=%d，期望 0", got)
	}
}
