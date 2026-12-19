package check

import (
	"encoding/json"
	"math"
	"testing"
)

// TestHistoryScoreConsumersAgree 固化三处历史分消费点的统一口径：
// 同一输入在载入、排序、评分三处必须得到同一个数值解释，
// 差异只在默认值：载入与排序以 0 代表「无分数」，评分以 10 为起点。
func TestHistoryScoreConsumersAgree(t *testing.T) {
	cases := []struct {
		name    string
		value   any
		missing bool
		want    int
		ok      bool
	}{
		{"int", 12, false, 12, true},
		{"uint64", uint64(9), false, 9, true},
		{"float64 整值", 7.0, false, 7, true},
		{"string 数值", "5", false, 5, true},
		{"json.Number", json.Number("3"), false, 3, true},
		{"float64 NaN", math.NaN(), false, 0, false},
		{"string 非数值", "abc", false, 0, false},
		{"缺失", nil, true, 0, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fresh := func() map[string]any {
				p := map[string]any{"name": "n"}
				if !tc.missing {
					p["history_score"] = tc.value
				}
				return p
			}

			// 评分：可信值原样作起点，缺失或非法回默认 10。
			wantInitial := tc.want
			if !tc.ok {
				wantInitial = 10
			}
			if got := initialHistoryScore(fresh()); got != wantInitial {
				t.Errorf("评分起点 = %d, want %d", got, wantInitial)
			}

			// 排序键：缺失或非法等价 0，NaN 不得参与比较。
			if got := historyScoreOrZero(fresh()); got != tc.want {
				t.Errorf("排序键 = %d, want %d", got, tc.want)
			}

			// 载入：有键就地归一为 int，缺失保持缺失。
			p := fresh()
			normalizeLoadedHistoryScore(p)
			if tc.missing {
				if v, exists := p["history_score"]; exists {
					t.Fatalf("缺失分数不应被写成键，实际 %v", v)
				}
				return
			}
			if got, isInt := p["history_score"].(int); !isInt || got != tc.want {
				t.Fatalf("载入归一 = %v(%T), want int %d", p["history_score"], p["history_score"], tc.want)
			}
		})
	}
}

// TestSortHistoryPoolByScoreUnifiesTypes 锁定排序真的按统一口径比较：
// 同分不同 Go 类型不得因类型断言失败而被当成 0 排到最后。
func TestSortHistoryPoolByScoreUnifiesTypes(t *testing.T) {
	pool := []map[string]any{
		{"name": "str", "history_score": "12"},
		{"name": "uint", "history_score": uint64(12)},
		{"name": "nan", "history_score": math.NaN()},
		{"name": "int", "history_score": 3},
	}
	sortHistoryPoolByScore(pool)
	if pool[len(pool)-1]["name"] != "nan" {
		t.Fatalf("NaN 应等价 0 排在最后，实际顺序 %v", pool)
	}
	pos := map[any]int{}
	for i, p := range pool {
		pos[p["name"]] = i
	}
	if pos["int"] < pos["str"] || pos["int"] < pos["uint"] {
		t.Fatalf("3 分不应排在 12 分之前，实际 %v", pool)
	}
}
