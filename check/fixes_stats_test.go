package check

import (
	"errors"
	"log/slog"
	"strings"
	"testing"
)

func TestIsAliveResultFiltersSlowSkipped(t *testing.T) {
	cases := []struct {
		state string
		want  bool
	}{
		{"", true},
		{"alive", true},
		{"slow", false},
		{"skipped", false},
	}
	for _, tc := range cases {
		r := Result{Proxy: map[string]any{"name": "🇯🇵JP_1", "type": "vless", "sub_url": "u"}}
		if tc.state != "" {
			r.Proxy["_state"] = tc.state
		}
		if got := isAliveResult(r); got != tc.want {
			t.Fatalf("_state=%q isAlive=%v want %v", tc.state, got, tc.want)
		}
	}
	if isAliveResult(Result{}) {
		t.Fatal("nil Proxy 应不可用")
	}
	// skipped:bool 无 _state（协议过滤直通路径），须判不可用，与 save countAlive 一致
	skippedBool := Result{Proxy: map[string]any{"name": "🇯🇵JP_1", "type": "vless", "skipped": true}}
	if isAliveResult(skippedBool) {
		t.Fatal("skipped:bool=true 且无 _state 应判不可用")
	}
	aliveBool := Result{Proxy: map[string]any{"name": "🇯🇵JP_1", "type": "vless", "skipped": false}}
	if !isAliveResult(aliveBool) {
		t.Fatal("skipped:bool=false 且无 _state 应判可用")
	}
}

// TestSkippedBoolExcludedFromCollectAndReport 单组报告与全局收集对 skipped:bool 口径一致：
// 同一份 results 里该节点既不进全局池，也不进单组 alive 统计。
func TestSkippedBoolExcludedFromCollectAndReport(t *testing.T) {
	ResetGlobalAliveNodes()
	defer ResetGlobalAliveNodes()
	alive := Result{Proxy: map[string]any{"name": "🇯🇵JP_1", "type": "vless", "server": "1.1.1.1", "port": 443, "password": "p1"}}
	skipped := Result{Proxy: map[string]any{"name": "🇯🇵JP_2", "type": "vless", "server": "2.2.2.2", "port": 443, "password": "p2", "skipped": true}}
	results := []Result{alive, skipped}
	CollectGroupAliveNodes(results, "g1")
	if got := GlobalAliveCount(); got != 1 {
		t.Fatalf("Collect 应只收 1 个可用节点，实得 %d", got)
	}
	// 单组报告同一判据：逐个过 isAliveResult 的计数应与全局池一致
	n := 0
	for _, r := range results {
		if isAliveResult(r) {
			n++
		}
	}
	if n != GlobalAliveCount() {
		t.Fatalf("单组判据计数 %d 与全局池 %d 不一致", n, GlobalAliveCount())
	}
}

func TestApplyNodeToStatsDoubleFlagCountedOnce(t *testing.T) {
	s := newAnalysisStats()
	applyNodeToStats(s, "🇭🇰🇸🇬 HK-SG中转_1", "vless", 0, false, NodeTag{})
	sum := 0
	for _, v := range s.Countries {
		sum += v
	}
	if s.Total != 1 || sum != 1 {
		t.Fatalf("双旗节点 Total=%d geographySum=%d Countries=%v，期望都为1", s.Total, sum, s.Countries)
	}
	if s.Countries["HK"] != 1 {
		t.Fatalf("双旗应只取首旗 HK，实得 %v", s.Countries)
	}
}

func TestSaveDetailedAnalysisLogsSaveFailure(t *testing.T) {
	origSave := saveStats
	origDefault := slog.Default()
	defer func() { saveStats = origSave; slog.SetDefault(origDefault) }()

	var logBuf strings.Builder
	slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, nil)))
	saveStats = func([]byte, string, string) error { return errors.New("inject-fail") }

	ResetGlobalAliveNodes()
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("saveDetailedAnalysis panic: %v", r)
		}
	}()
	global := newAnalysisStats()
	applyNodeToStats(global, "🇭🇰🇸🇬 HK-SG中转_1", "vless", 0, false, NodeTag{})
	saveDetailedAnalysis(global, nil, nil, 0, nil, 0, 0, false, nil)
	if !strings.Contains(logBuf.String(), "subs-analysis.yaml") || !strings.Contains(logBuf.String(), "inject-fail") {
		t.Fatalf("SaveToStats 失败应有日志且带文件名，实得 %q", logBuf.String())
	}
	if global.Total != 1 {
		t.Fatalf("失败不应改变统计，Total=%d", global.Total)
	}
	sum := 0
	for _, v := range global.Countries {
		sum += v
	}
	if sum != global.Total {
		t.Fatalf("保存路径应已 reconcile，sum=%d Total=%d", sum, global.Total)
	}
}
