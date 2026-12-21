package save

// 2026-12-21 性能基线的可复现基准（只测，不改行为）。
//
// 运行方式：
//   go test ./save/ -run '^$' -bench 'BenchmarkReview' -benchmem -count 1

import (
	"fmt"
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// reviewBenchSaveNode 构造一个字段齐全的节点，覆盖落盘前的清洗路径：
// 嵌套 map、[]byte、内部状态字段、带查询串的来源 URL。
func reviewBenchSaveNode(i int) map[string]any {
	return map[string]any{
		"name":          fmt.Sprintf("🇭🇰HK²_%d|免费A", i),
		"raw_name":      fmt.Sprintf("HK-%d", i),
		"type":          "vless",
		"server":        fmt.Sprintf("node%d.example.com", i%500),
		"port":          443,
		"uuid":          fmt.Sprintf("uuid-%d", i),
		"network":       "ws",
		"servername":    fmt.Sprintf("sni%d.example.com", i%50),
		"ws-opts":       map[string]any{"path": "/ws", "headers": map[string]any{"Host": fmt.Sprintf("cdn%d.example.com", i%100)}},
		"reality-opts":  map[string]any{"public-key": "pk", "short-id": []byte("abcd")},
		"plugin-opts":   map[string]any{"mode": "tls", "host": []byte("plugin.example.com")},
		"_state":        "alive",
		"_state_reason": "测活通过",
		"sub_url":       "https://sub.example.com/api?token=secret",
		"history_score": "12.5",
		"skipped":       false,
	}
}

// reviewBenchSaveNodes 生成 n 个节点。
func reviewBenchSaveNodes(n int) []map[string]any {
	nodes := make([]map[string]any, n)
	for i := range nodes {
		nodes[i] = reviewBenchSaveNode(i)
	}
	return nodes
}

// reviewBenchCloneSaveNodes 浅拷贝节点 map，避免被测函数写回的缓存字段影响下一次迭代。
func reviewBenchCloneSaveNodes(src []map[string]any) []map[string]any {
	out := make([]map[string]any, len(src))
	for i, m := range src {
		cp := make(map[string]any, len(m))
		for k, v := range m {
			cp[k] = v
		}
		out[i] = cp
	}
	return out
}

var reviewBenchSaveSink map[string]any
var reviewBenchListSink []map[string]any
var reviewBenchViewSink nodeViewPayload

// BenchmarkReviewSanitizeProxyForYAML 度量单节点递归清洗（每节点落盘都跑）。
func BenchmarkReviewSanitizeProxyForYAML(b *testing.B) {
	node := reviewBenchSaveNode(42)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		reviewBenchSaveSink = sanitizeProxyForYAML(node)
	}
}

// BenchmarkReviewResolveIndexPlaceholders3000 度量 3000 节点的序号占位符回填。
func BenchmarkReviewResolveIndexPlaceholders3000(b *testing.B) {
	tmpl := make([]map[string]any, 3000)
	for i := range tmpl {
		tmpl[i] = map[string]any{
			"name": fmt.Sprintf("mtf%s|%s", config.NameIndexPlaceholder, []string{"机房", "住宅", "移动网络"}[i%3]),
		}
	}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		nodes := reviewBenchCloneSaveNodes(tmpl)
		b.StartTimer()
		resolveIndexPlaceholders(nodes, "|")
	}
}

// BenchmarkReviewBuildNodeViewPayload3000 度量前端明细载荷的构造。
func BenchmarkReviewBuildNodeViewPayload3000(b *testing.B) {
	nodes := reviewBenchSaveNodes(3000)
	speeds := make([]int, len(nodes))
	for i := range speeds {
		speeds[i] = 1024 + i
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		reviewBenchViewSink = buildNodeViewPayload("bench-group", nodes, speeds)
	}
}

// BenchmarkReviewDeduplicateByProxyKey3000 度量历史池落盘前的指纹去重。
func BenchmarkReviewDeduplicateByProxyKey3000(b *testing.B) {
	tmpl := reviewBenchSaveNodes(3000)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		nodes := reviewBenchCloneSaveNodes(tmpl)
		b.StartTimer()
		reviewBenchListSink = deduplicateByProxyKey(nodes)
	}
}
