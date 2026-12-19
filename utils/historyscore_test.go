package utils

import (
	"encoding/json"
	"math"
	"testing"
)

// TestNormalizeHistoryScore 固化三处历史分消费点共用的唯一口径。
// 每行同时表达「值 → 分数」与「是否可信」：ok=false 的调用方按缺失处理，
// 不能当真实 0 分。
func TestNormalizeHistoryScore(t *testing.T) {
	cases := []struct {
		name string
		v    any
		want int
		ok   bool
	}{
		{"int", int(7), 7, true},
		{"int8 负数", int8(-3), -3, true},
		{"int64", int64(12), 12, true},
		{"uint", uint(5), 5, true},
		{"uint64", uint64(9), 9, true},
		{"float 整值", float64(12), 12, true},
		{"float32 整值", float32(4), 4, true},
		{"float 小数", float64(12.5), 0, false},
		{"float NaN", math.NaN(), 0, false},
		{"float +Inf", math.Inf(1), 0, false},
		{"float -Inf", math.Inf(-1), 0, false},
		{"字符串整数", "12", 12, true},
		{"字符串带空白", " 12 ", 12, true},
		{"字符串浮点整值", "12.0", 12, true},
		{"字符串小数", "12.5", 0, false},
		{"字符串非数值", "abc", 0, false},
		{"字符串 NaN", "NaN", 0, false},
		{"json.Number 整数", json.Number("42"), 42, true},
		{"json.Number 小数", json.Number("42.5"), 0, false},
		{"nil", nil, 0, false},
		{"bool", true, 0, false},
		{"map", map[string]any{"x": 1}, 0, false},
	}
	for _, tc := range cases {
		got, ok := NormalizeHistoryScore(tc.v)
		if got != tc.want || ok != tc.ok {
			t.Errorf("%s: NormalizeHistoryScore(%T %v)=(%d,%v)，want (%d,%v)",
				tc.name, tc.v, tc.v, got, ok, tc.want, tc.ok)
		}
	}
}

// TestNormalizeHistoryScoreSortTotalOrder 保证 NaN/异型值不会破坏排序：
// 归一后的集合必须是全序（同一输入恒得同一 int）。
func TestNormalizeHistoryScoreSortTotalOrder(t *testing.T) {
	values := []any{math.NaN(), "12", uint64(12), 12.0, "abc", nil, math.Inf(1)}
	first := make([]int, len(values))
	for i, v := range values {
		first[i], _ = NormalizeHistoryScore(v)
	}
	for round := 0; round < 3; round++ {
		for i, v := range values {
			if got, _ := NormalizeHistoryScore(v); got != first[i] {
				t.Fatalf("同一值第 %d 轮归一结果漂移：%v → %d，首轮 %d", round, v, got, first[i])
			}
		}
	}
	// "12" / uint64(12) / 12.0 必须同分。
	if first[1] != first[2] || first[2] != first[3] {
		t.Fatalf("同值不同型应同分，got %d %d %d", first[1], first[2], first[3])
	}
}
