package check

import "testing"

// TestHistoryScoreWriteBackCappedAtMax 是评分写回的 characterization 护栏：
// 未修改的基线已经封顶 20 并正确扣分，本测试不冒充旧缺陷红灯。
// 它锁定回收通道与写回值，配合受控破坏验证证明 20 上限不是漏测。
func TestHistoryScoreWriteBackCappedAtMax(t *testing.T) {
	const token = "tok"
	cases := []struct {
		name   string
		score  int
		state  string
		speed  int
		result *Result
		want   int
	}{
		{name: "19分成功加1封顶20", score: 19, state: "success", want: 20},
		{name: "20分成功仍封顶20", score: 20, state: "success", want: 20},
		{name: "20分未测保持20", score: 20, state: "untested", want: 20},
		{name: "20分成功的高速与媒体奖励仍封顶20", score: 20, state: "success", speed: 60 * 1024 * 1024, result: &Result{Openai: true}, want: 20},
		{name: "20分测活失败扣2得18", score: 20, state: "alive_fail", want: 18},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pc := &ProxyChecker{trustedHistoryToken: token, historyChan: make(chan map[string]any, 8)}
			node := map[string]any{
				"name":            "history-candidate",
				"history_score":   tc.score,
				"_history_source": token,
			}
			pc.scoreAndRecycle(node, tc.state, tc.speed, tc.result)

			select {
			case got := <-pc.historyChan:
				score, ok := got["history_score"].(int)
				if !ok {
					t.Fatalf("history_score 应为 int，实际 %T (%v)", got["history_score"], got["history_score"])
				}
				if score != tc.want {
					t.Errorf("history_score 应为 %d，实际 %d", tc.want, score)
				}
			default:
				t.Fatal("分数为正时应收进 historyChan")
			}
		})
	}

	t.Run("1分测活失败不回收不删代理不写分", func(t *testing.T) {
		const groupProxy = "http://user:pass@proxy.example:8080"
		pc := &ProxyChecker{trustedHistoryToken: token, historyChan: make(chan map[string]any, 8)}
		node := map[string]any{
			"name":            "low-score-history",
			"history_score":   1,
			"_history_source": token,
			"group_proxy":     groupProxy,
		}
		pc.scoreAndRecycle(node, "alive_fail", 0, nil)

		select {
		case got := <-pc.historyChan:
			t.Fatalf("扣分后为零不得回收，实际收到 %v", got)
		default:
		}
		if got, exists := node["group_proxy"]; !exists || got != groupProxy {
			t.Errorf("未回收不得删除或改写 group_proxy，实际 exists=%v value=%v", exists, got)
		}
		if got, exists := node["history_score"]; !exists || got != 1 {
			t.Errorf("未回收不得改写 history_score，期望仍为 1，实际 exists=%v value=%v", exists, got)
		}
	})
}

// TestRecordHistoryOutcomeOwnsScoreAndProvenance 直接锁定 helper 的完整写回契约：
// 来源凭据先消费，旧回环 URL 兜底仍生效，只有最终正分才清理 group_proxy 并写回；
// helper 自身不投递 historyChan，投递由 scoreAndRecycle 在返回 true 后负责。
func TestRecordHistoryOutcomeOwnsScoreAndProvenance(t *testing.T) {
	const token = "tok"
	const groupProxy = "http://user:pass@proxy.example:8080"

	t.Run("合法来源凭据记分并回收且不投递通道", func(t *testing.T) {
		pc := &ProxyChecker{trustedHistoryToken: token, historyChan: make(chan map[string]any, 2)}
		node := map[string]any{
			"name":            "trusted",
			"history_score":   12,
			"raw_name":        "raw",
			"_history_source": token,
			"group_proxy":     groupProxy,
		}
		if ok := recordHistoryOutcome(node, token, "success", 0, nil); !ok {
			t.Fatal("合法历史来源成功应回收")
		}
		if got, ok := node["history_score"].(int); !ok || got != 13 {
			t.Errorf("合法历史来源 12 分成功应写回 13，实际 %T (%v)", node["history_score"], node["history_score"])
		}
		if node["raw_name"] != "raw" {
			t.Errorf("合法历史来源应保留 raw_name，实际 %v", node["raw_name"])
		}
		if _, exists := node["_history_source"]; exists {
			t.Error("历史来源凭据必须在 helper 内消费")
		}
		if _, exists := node["group_proxy"]; exists {
			t.Error("回收时必须删除 group_proxy")
		}
		if len(pc.historyChan) != 0 {
			t.Error("recordHistoryOutcome 本身不得向 historyChan 投递")
		}
	})

	t.Run("伪造来源凭据不认且清掉伪造分与原名", func(t *testing.T) {
		pc := &ProxyChecker{trustedHistoryToken: token, historyChan: make(chan map[string]any, 2)}
		node := map[string]any{
			"name":            "forged",
			"history_score":   20,
			"raw_name":        "fake",
			"_history_source": "wrong",
			"sub_url":         "https://example.com/sub",
			"group_proxy":     groupProxy,
		}
		if ok := recordHistoryOutcome(node, token, "alive_fail", 0, nil); ok {
			t.Fatal("伪造来源且测活失败不应回收")
		}
		if _, exists := node["history_score"]; exists {
			t.Errorf("伪造来源的 history_score 必须删除，实际 %v", node["history_score"])
		}
		if _, exists := node["raw_name"]; exists {
			t.Errorf("伪造来源的 raw_name 必须删除，实际 %v", node["raw_name"])
		}
		if _, exists := node["_history_source"]; exists {
			t.Error("伪造来源凭据必须在 helper 内消费")
		}
		if got, exists := node["group_proxy"]; !exists || got != groupProxy {
			t.Errorf("不回收不得删除或改写 group_proxy，实际 exists=%v value=%v", exists, got)
		}
		if len(pc.historyChan) != 0 {
			t.Error("recordHistoryOutcome 本身不得向 historyChan 投递")
		}
	})

	t.Run("旧本机回环 URL 兜底", func(t *testing.T) {
		cases := []struct {
			name string
			url  string
		}{
			{name: "127.0.0.1 的 history.yaml", url: "http://127.0.0.1:8199/group/g/history.yaml"},
			{name: "localhost 的 all.yaml", url: "http://localhost:8199/group/g/all.yaml"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				node := map[string]any{
					"name":          "legacy",
					"history_score": 10,
					"sub_url":       tc.url,
					"group_proxy":   groupProxy,
				}
				if ok := recordHistoryOutcome(node, token, "alive_fail", 0, nil); !ok {
					t.Fatal("旧本机回环历史 URL 节点测活失败应回收")
				}
				if got, ok := node["history_score"].(int); !ok || got != 8 {
					t.Errorf("旧本机回环历史 URL 节点 10 分失败应写回 8，实际 %T (%v)", node["history_score"], node["history_score"])
				}
				if _, exists := node["group_proxy"]; exists {
					t.Error("旧本机回环回收入池时必须删除 group_proxy")
				}
			})
		}
	})

	t.Run("正分回收与零分不回收边界", func(t *testing.T) {
		cases := []struct {
			name           string
			start          int
			wantOK         bool
			wantScore      int
			wantGroupProxy bool
		}{
			{name: "3分失败扣至1分回收", start: 3, wantOK: true, wantScore: 1},
			{name: "2分失败扣至0分不回收", start: 2, wantOK: false, wantScore: 2, wantGroupProxy: true},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				node := map[string]any{
					"name":            "boundary",
					"history_score":   tc.start,
					"_history_source": token,
					"group_proxy":     groupProxy,
				}
				if ok := recordHistoryOutcome(node, token, "alive_fail", 0, nil); ok != tc.wantOK {
					t.Errorf("回收结果应为 %v，实际 %v", tc.wantOK, ok)
				}
				if got, ok := node["history_score"].(int); !ok || got != tc.wantScore {
					t.Errorf("history_score 应为 %d，实际 %T (%v)", tc.wantScore, node["history_score"], node["history_score"])
				}
				gotProxy, proxyExists := node["group_proxy"]
				if tc.wantGroupProxy {
					if !proxyExists || gotProxy != groupProxy {
						t.Errorf("零分不回收应保留 group_proxy，实际 exists=%v value=%v", proxyExists, gotProxy)
					}
				} else if proxyExists {
					t.Error("正分回收必须删除 group_proxy")
				}
				if _, exists := node["_history_source"]; exists {
					t.Error("正分与零分边界都必须消费历史来源凭据")
				}
			})
		}
	})
}
