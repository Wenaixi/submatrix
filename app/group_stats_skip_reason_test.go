package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/Wenaixi/submatrix/config"
	"github.com/gin-gonic/gin"
)

// TestGroupStatsAggregatesStructuredSkipReasons 走真实 handler，锁定四键固定、
// 跳过原因只按结构化 code 分类、中文 reason 不影响分类、alive/slow 不消费、
// 未知状态计入 skipped，以及无数据组仍返回四键全零。
func TestGroupStatsAggregatesStructuredSkipReasons(t *testing.T) {
	old := config.Current()
	t.Cleanup(func() { config.Store(old) })
	gin.SetMode(gin.TestMode)

	dir := t.TempDir()
	source := "https://source.example/sub"
	config.Store(&config.Config{
		OutputDir:  dir,
		ListenPort: ":18199",
		Groups: []config.GroupConfig{
			{Name: "structured", URLs: []string{source}},
			{Name: "reason-variant", URLs: []string{source}},
			{Name: "empty", URLs: []string{"https://empty.example/sub"}},
		},
	})

	makeNodes := func(reasons []string) []map[string]any {
		t.Helper()
		if len(reasons) != 8 {
			t.Fatalf("夹具需要 8 条中文原因，实际 %d", len(reasons))
		}
		return []map[string]any{
			{"name": "alive", "type": "ss", "state": "alive", "source": source, "reason": reasons[0], "reason_code": "protocol_filter"},
			{"name": "slow", "type": "ss", "state": "slow", "source": source, "reason": reasons[1], "reason_code": "region_filter"},
			{"name": "proto", "type": "vless", "state": "skipped", "source": source, "reason": reasons[2], "reason_code": "protocol_filter"},
			{"name": "region", "type": "vless", "state": "skipped", "source": source, "reason": reasons[3], "reason_code": "region_filter"},
			{"name": "port", "type": "vless", "state": "skipped", "source": source, "reason": reasons[4], "reason_code": "port_invalid"},
			{"name": "missing-code", "type": "vless", "state": "skipped", "source": source, "reason": reasons[5]},
			{"name": "invalid-code", "type": "vless", "state": "skipped", "source": source, "reason": reasons[6], "reason_code": "Protocol_Filter"},
			{"name": "unknown-state", "type": "vless", "state": "mystery", "source": source, "reason": reasons[7]},
		}
	}
	reasonsA := []string{
		"活节点中文原因", "慢节点中文原因",
		"协议在过滤列表内", "地区不在允许列表内", "端口非法",
		"协议在过滤列表内", "地区不在允许列表内", "协议在过滤列表内",
	}
	reasonsB := []string{"甲", "乙", "丙", "丁", "戊", "己", "庚", "辛"}
	write := func(group string, reasons []string) {
		t.Helper()
		body, err := json.Marshal(map[string]any{
			"group": group,
			"total": 8, "alive": 1, "skipped": 6, "slow": 1,
			"nodes": makeNodes(reasons),
		})
		if err != nil {
			t.Fatalf("构造 %s 夹具失败: %v", group, err)
		}
		writeStatsFixture(t, dir, group, string(body))
	}
	write("structured", reasonsA)
	write("reason-variant", reasonsB)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/groups/stats", nil)
	(&App{}).getGroupStats(c)
	if w.Code != http.StatusOK {
		t.Fatalf("stats status = %d, body=%s", w.Code, w.Body.String())
	}
	var resp struct {
		Groups map[string]struct {
			Total       int            `json:"total"`
			Alive       int            `json:"alive"`
			Skipped     int            `json:"skipped"`
			Slow        int            `json:"slow"`
			HasData     bool           `json:"hasData"`
			SkipReasons map[string]int `json:"skipReasons"`
		} `json:"groups"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析 stats 响应失败: %v\n%s", err, w.Body.String())
	}

	wantReasons := map[string]int{
		"protocol_filter": 1,
		"region_filter":   1,
		"port_invalid":    1,
		"unknown":         3,
	}
	for _, name := range []string{"structured", "reason-variant"} {
		g, ok := resp.Groups[name]
		if !ok {
			t.Fatalf("响应缺少组 %s: %s", name, w.Body.String())
		}
		if !g.HasData || g.Total != 8 || g.Alive != 1 || g.Skipped != 6 || g.Slow != 1 {
			t.Fatalf("%s 总量不符: %+v", name, g)
		}
		if g.Total != g.Alive+g.Skipped+g.Slow {
			t.Fatalf("%s total 不变式被破坏: %+v", name, g)
		}
		if !reflect.DeepEqual(g.SkipReasons, wantReasons) {
			t.Fatalf("%s skipReasons = %#v，期望 %#v", name, g.SkipReasons, wantReasons)
		}
	}

	empty, ok := resp.Groups["empty"]
	if !ok {
		t.Fatalf("响应缺少无数据组 empty: %s", w.Body.String())
	}
	if empty.HasData {
		t.Fatalf("empty 不应有数据: %+v", empty)
	}
	wantEmpty := map[string]int{
		"protocol_filter": 0,
		"region_filter":   0,
		"port_invalid":    0,
		"unknown":         0,
	}
	if !reflect.DeepEqual(empty.SkipReasons, wantEmpty) {
		t.Fatalf("无数据组 skipReasons 应为固定四键全零，实际 %#v", empty.SkipReasons)
	}
	if empty.Total != empty.Alive+empty.Skipped+empty.Slow {
		t.Fatalf("无数据组 total 不变式被破坏: %+v", empty)
	}
}

// TestCloneGroupStatCopiesSkipReasons 锁定摘要克隆会独立复制四键计数，
// 并且未带该字段的旧摘要也会得到固定四键全零。
func TestCloneGroupStatCopiesSkipReasons(t *testing.T) {
	original := groupStat{SkipReasons: map[string]int{
		"protocol_filter": 2,
		"region_filter":   3,
		"port_invalid":    4,
		"unknown":         5,
	}}
	want := map[string]int{
		"protocol_filter": 2,
		"region_filter":   3,
		"port_invalid":    4,
		"unknown":         5,
	}
	cloned := cloneGroupStat(original)
	if !reflect.DeepEqual(cloned.SkipReasons, want) {
		t.Fatalf("cloneGroupStat SkipReasons = %#v，期望 %#v", cloned.SkipReasons, want)
	}
	cloned.SkipReasons["protocol_filter"] = 99
	if original.SkipReasons["protocol_filter"] != 2 {
		t.Fatalf("修改克隆的 SkipReasons 污染了原摘要，原值=%d", original.SkipReasons["protocol_filter"])
	}

	zero := cloneGroupStat(groupStat{})
	wantZero := map[string]int{
		"protocol_filter": 0,
		"region_filter":   0,
		"port_invalid":    0,
		"unknown":         0,
	}
	if !reflect.DeepEqual(zero.SkipReasons, wantZero) {
		t.Fatalf("旧摘要克隆后的 SkipReasons = %#v，期望固定四键全零", zero.SkipReasons)
	}
}
