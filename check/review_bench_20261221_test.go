package check

// 2026-12-21 性能基线的可复现基准（只测，不改行为）。
//
// 运行方式：
//   go test ./check/ -run '^$' -bench 'BenchmarkReview' -benchmem -count 1

import (
	"fmt"
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// reviewBenchNames 覆盖四类角标、复合角标、裸国旗与海盗旗，
// 与真实机场命名同形。
func reviewBenchNames(n int) []string {
	base := []string{
		"🇭🇰HK¹_1|免费A",
		"🇺🇸US¹-US⁰_2|免费A",
		"🇯🇵JP⁰_3|机场",
		"🇸🇬SG²_4|中转",
		"🏴‍☠️_5|未知",
		"🇩🇪DE⁻¹_6|墙",
	}
	names := make([]string, n)
	for i := range names {
		names[i] = base[i%len(base)]
	}
	return names
}

// reviewBenchResults 构造 n 个可用节点结果，节点指纹各不相同。
func reviewBenchResults(n int) []Result {
	results := make([]Result, n)
	for i := range results {
		results[i] = Result{
			Proxy: map[string]any{
				"name":       fmt.Sprintf("🇭🇰HK²_%d|免费A", i),
				"type":       "vless",
				"server":     fmt.Sprintf("node%d.example.com", i),
				"port":       443,
				"uuid":       fmt.Sprintf("uuid-%d", i),
				"network":    "ws",
				"servername": fmt.Sprintf("sni%d.example.com", i%100),
				"_state":     "alive",
			},
			Speed:   1024 + i,
			Country: "HK",
		}
	}
	return results
}

var reviewBenchClassSink string
var reviewBenchStatsSink int
var reviewBenchNameSink string

// BenchmarkReviewBuildNameFromBlocks 度量命名拼装：国家、序号占位符、
// 速度、ISP 与自定义后缀五个块，是每节点改名都要走的纯计算路径。
func BenchmarkReviewBuildNameFromBlocks(b *testing.B) {
	ctx := nameBlockContext{
		blocks: []config.NameBlock{
			{Type: config.NameBlockCountry},
			{Type: config.NameBlockIndex},
			{Type: config.NameBlockSpeed},
			{Type: config.NameBlockISP},
			{Type: config.NameBlockCustom, Text: "免费A"},
		},
		separator:   "|",
		country:     "HK",
		countryTag:  "HK²",
		enhancedTag: true,
		groupName:   "mtf",
		rawName:     "HK-01",
		speed:       2048,
		ispTag:      "机房",
		res:         &Result{},
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		reviewBenchNameSink = buildNameFromBlocks(ctx)
	}
}

// BenchmarkReviewClassifyByTag 度量角标归类（每节点都跑一次）。
func BenchmarkReviewClassifyByTag(b *testing.B) {
	names := reviewBenchNames(3000)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for _, name := range names {
			cat, code := classifyByTag(name)
			reviewBenchClassSink = cat + code
		}
	}
}

// BenchmarkReviewApplyNodeToStats 度量 3000 个节点累计进统计结构。
func BenchmarkReviewApplyNodeToStats(b *testing.B) {
	names := reviewBenchNames(3000)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s := newAnalysisStats()
		for _, name := range names {
			applyNodeToStats(s, name, "vless", 1024, true, NodeTag{})
		}
		reviewBenchStatsSink = s.Total
	}
}

// BenchmarkReviewCollectGroupAliveNodes 度量 3000 个结果并入全局去重集合。
func BenchmarkReviewCollectGroupAliveNodes(b *testing.B) {
	results := reviewBenchResults(3000)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		ResetGlobalAliveNodes()
		b.StartTimer()
		CollectGroupAliveNodes(results, "bench-group")
	}
	b.StopTimer()
	reviewBenchStatsSink = GlobalAliveCount()
}
