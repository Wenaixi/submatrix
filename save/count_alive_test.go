package save

import (
	"testing"

	"github.com/Wenaixi/submatrix/check"
)

// TestCountAliveMatchesCheckCountAlive 防止两份可用判据再次分叉：
// save 层与 check 层对同一份混合结果必须给出相同计数。
// 任何一侧改回 len(results)、或漏掉 skipped:bool 回退，本断言即失败。
func TestCountAliveMatchesCheckCountAlive(t *testing.T) {
	results := []check.Result{
		{Proxy: map[string]any{"name": "alive-1", "type": "vless"}},
		{Proxy: map[string]any{"name": "slow-1", "type": "vless", "_state": "slow"}},
		{Proxy: map[string]any{"name": "skipped-state", "type": "vless", "_state": "skipped"}},
		{Proxy: map[string]any{"name": "skipped-bool", "type": "vless", "skipped": true}},
		{Proxy: map[string]any{"name": "region-filtered", "type": "vless", "_state": "skipped", "_state_reason": "地区不在允许列表内"}},
		{},
	}
	got, want := countAlive(results), check.CountAlive(results)
	if got != want {
		t.Fatalf("save.countAlive=%d 与 check.CountAlive=%d 分叉", got, want)
	}
	if want != 1 {
		t.Fatalf("check.CountAlive=%d，期望 1（只有 alive-1 算可用）", want)
	}
}
