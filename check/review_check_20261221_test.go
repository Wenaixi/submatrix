package check

// 2026-12-21 审查修复的回归测试（修复单元 check）。
// 每条断言都必须在对应修复之前失败，修复之后通过。

import (
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// TestReviewMediaTagStripGeminiMinus 锁定 check-core-main-r1：
// GeminiTag 会产出 GM⁻（EU 节点）与 GM⁻-DE（EU 且解锁地区与节点地区不一致），
// reStripMediaTag 必须把它们整段剥除，不能只删掉 GM 而把上标留在名字里。
func TestReviewMediaTagStripGeminiMinus(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"🇯🇵JP²_1|GM⁻", "🇯🇵JP²_1"},
		{"🇩🇪DE²_1|GM⁻-DE", "🇩🇪DE²_1"},
		// 正向对照：同族既有形态仍须整段剥除，防止修法把范围收得过窄。
		{"🇯🇵JP²_1|GM", "🇯🇵JP²_1"},
		{"🇯🇵JP²_1|GM⁺", "🇯🇵JP²_1"},
		{"🇯🇵JP²_1|GMˀ", "🇯🇵JP²_1"},
		{"🇯🇵JP²_1|GM-DE", "🇯🇵JP²_1"},
	}
	for _, c := range cases {
		if got := reStripMediaTag.ReplaceAllString(c.in, ""); got != c.want {
			t.Errorf("剥除媒体标签 %q = %q, want %q", c.in, got, c.want)
		}
	}
}

// TestReviewAbortedRoundKeepsAnalysisReport 锁定 check-core-support-r3：
// 中止轮（强制关闭 / 进程关闭）不得覆盖上一份正式分析报告。
// 落盘点是 checkSubsSuccessRate（subs-filter.yaml）与
// saveDetailedAnalysis（subs-analysis.yaml），测试用 saveStats 注入捕获。
func TestReviewAbortedRoundKeepsAnalysisReport(t *testing.T) {
	mustConfigForTest(t)

	origSave := saveStats
	t.Cleanup(func() { saveStats = origSave })
	var writes []string
	saveStats = func(_ []byte, name string, _ string) error {
		writes = append(writes, name)
		return nil
	}

	origForce := ForceClose.Load()
	t.Cleanup(func() { ForceClose.Store(origForce) })

	pc := &ProxyChecker{grp: config.ResolvedGroupConfig{Name: "g"}}
	pc.results = []Result{{Proxy: map[string]any{"name": "🇭🇰HK²_1", "type": "vless"}}}

	ForceClose.Store(true)
	pc.GenerateAnalysisReport()
	if len(writes) != 0 {
		t.Fatalf("中止轮不得落盘分析报告，实际写了 %v", writes)
	}

	// 正向对照：未中止时仍会写，证明上面的断言不是恒真。
	ForceClose.Store(false)
	pc.GenerateAnalysisReport()
	if len(writes) == 0 {
		t.Fatal("未中止时应正常落盘分析报告")
	}
}
