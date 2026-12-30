package check

import (
	"testing"
	"time"

	proxyutils "github.com/Wenaixi/submatrix/proxy"
	"github.com/goccy/go-yaml"
)

// 本轮系列修复的回归验证集合。

// 1) 地区之和必须等于 Total（漏计/重复计数都会破坏这条不变式）
func TestInvariantCountrySumEqualsTotal(t *testing.T) {
	cases := []string{
		"🏴‍☠️_1|免费A",  // 海盗旗：无地区 -> Unknown
		"🇭🇰HK⁻¹",      // CF block 角标
		"🇺🇸US⁰",       // CF incon 角标（历史重复计数点）
		"🇸🇬SG¹⁺",      // CF con 双角标
		"🇹🇼TW²_1|MTF", // 非 CF
		"🇯🇵JP_1|X",    // 纯国旗
	}
	for _, n := range cases {
		s := newAnalysisStats()
		applyNodeToStats(s, n, "vless", 0, false, NodeTag{})
		sum := 0
		for _, v := range s.Countries {
			sum += v
		}
		if sum != s.Total {
			t.Errorf("%q: 地区之和=%d, Total=%d (不变式被破坏)", n, sum, s.Total)
		}
	}
}

// 2) 报告中带双引号与井号的字段不能破坏 YAML 解析。
// 必须断言生产 saveDetailedAnalysis 的真实输出：旧测试自己拼 YAML 再自己解析，
// 从不调用生产代码，把生产引号改回手工拼接它也照样通过（假绿）。
func TestReportYAMLWithQuotes(t *testing.T) {
	mustConfigForTest(t)

	// check_time 为零值时 prettyTime 返回 "-"，那本身不是合法 YAML 标量；
	// 生产路径里 CheckStartTime 在 run() 开头必定赋值，这里对齐真实前置条件。
	oldStart := CheckStartTime
	CheckStartTime = time.Now()
	t.Cleanup(func() { CheckStartTime = oldStart })

	origSave := saveStats
	defer func() { saveStats = origSave }()
	var captured []byte
	saveStats = func(data []byte, fileName, kind string) error {
		captured = append([]byte(nil), data...)
		return nil
	}

	// 双引号 + 井号都在同一个 URL 里：手工包引号会让 # 之后被当注释、
	// 内层 " 提前结束字符串。ErrMsg 形如 Go 标准库错误，自带双引号。
	subURL := `https://x.io/group/all.yaml#tag="quoted"`
	errMsg := `1次重试后失败: Get "https://x.io/a?token=t": EOF`

	proxyutils.SubStatsMutex.Lock()
	oldStats := proxyutils.SubStats
	proxyutils.SubStats = map[string]proxyutils.SubStat{subURL: {ErrMsg: errMsg}}
	proxyutils.SubStatsMutex.Unlock()
	defer func() {
		proxyutils.SubStatsMutex.Lock()
		proxyutils.SubStats = oldStats
		proxyutils.SubStatsMutex.Unlock()
	}()

	global := newAnalysisStats()
	applyNodeToStats(global, "🇯🇵JP_1|X", "vless", 0, false, NodeTag{})
	saveDetailedAnalysis(global, map[string]*AnalysisStats{}, []string{subURL}, 0, nil, 0, 0, false, nil)

	if len(captured) == 0 {
		t.Fatal("saveDetailedAnalysis 应通过 saveStats 落盘")
	}
	var parsed map[string]any
	if err := yaml.Unmarshal(captured, &parsed); err != nil {
		t.Fatalf("含引号/井号的报告应可解析: %v", err)
	}
	list, ok := parsed["subs_ranking_bad"].([]any)
	if !ok || len(list) != 1 {
		t.Fatalf("subs_ranking_bad 应有一项，实得 %v", parsed["subs_ranking_bad"])
	}
	item, ok := list[0].(map[string]any)
	if !ok {
		t.Fatalf("subs_ranking_bad[0] 应为映射，实得 %T", list[0])
	}
	if item["error"] != errMsg {
		t.Errorf("error 未完整保留: %v", item["error"])
	}
	if item["url"] != subURL {
		t.Errorf("url 的 # 被截断: %v", item["url"])
	}
}

// TestCompoundTagNotDoubleCounted 验证复合角标（US¹-US⁰）只计一次地区。
//
// 这是实际生产数据里抓到的 bug：🇺🇸US¹-US⁰_1|免费A 同时命中
// reCFConsistent（US¹）与 reCFInconsistent（US⁰），各加一次 Countries，
// 导致地区之和比 Total 多 2。修复后按优先级只取第一个命中的类别。
func TestCompoundTagNotDoubleCounted(t *testing.T) {
	cases := []string{
		"🇺🇸US¹-US⁰_1|免费A", // 生产数据里真实出现的复合标注
		"🇺🇸US¹-US⁰_2|免费A",
		"🇭🇰HK¹-HK⁻¹_1", // 理论上也可能出现的组合
		"🇸🇬SG²-SG¹_1",  // 非CF + CF
	}
	for _, n := range cases {
		s := newAnalysisStats()
		applyNodeToStats(s, n, "http", 0, false, NodeTag{})
		sum := 0
		for _, v := range s.Countries {
			sum += v
		}
		if sum != 1 || s.Total != 1 {
			t.Errorf("%q: 地区之和=%d Total=%d Countries=%v（复合角标被重复计数）",
				n, sum, s.Total, s.Countries)
		}
	}
}
