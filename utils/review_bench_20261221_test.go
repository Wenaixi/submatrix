package utils

// 2026-12-21 性能基线的可复现基准（只测，不改行为）。
//
// 运行方式：
//   go test ./utils/ -run '^$' -bench 'BenchmarkReview' -benchmem -count 1

import (
	"fmt"
	"testing"
)

// reviewBenchNode 构造一个字段齐全的节点，覆盖 GenerateProxyKey 的各条提取路径：
// server 大小写、SNI、ws-opts.Host、凭据、cipher 与 flow。
func reviewBenchNode(i int) map[string]any {
	return map[string]any{
		"name":       fmt.Sprintf("🇭🇰HK²_%d|免费A", i),
		"type":       "vless",
		"server":     fmt.Sprintf("Node%d.Example.COM", i%500),
		"port":       443,
		"uuid":       fmt.Sprintf("uuid-%d", i%700),
		"flow":       "xtls-rprx-vision",
		"network":    "ws",
		"servername": fmt.Sprintf("sni%d.example.com", i%50),
		"ws-opts": map[string]any{
			"path":    "/ws",
			"headers": map[string]any{"Host": fmt.Sprintf("cdn%d.example.com", i%100)},
		},
	}
}

// reviewBenchNodes 生成 n 个节点，其中约三分之一是重复指纹：
// 模拟多订阅源合并时的真实重复率。
func reviewBenchNodes(n int) []map[string]any {
	nodes := make([]map[string]any, n)
	for i := range nodes {
		nodes[i] = reviewBenchNode(i % (n * 2 / 3))
	}
	return nodes
}

// reviewBenchCloneNodes 浅拷贝每个节点 map，让每次迭代都从「无缓存」状态开始，
// 避免上一次迭代写入的 _dk 缓存把后续迭代测快。
func reviewBenchCloneNodes(src []map[string]any) []map[string]any {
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

var reviewBenchKeySink string
var reviewBenchNodeSink []map[string]any

// BenchmarkReviewGenerateProxyKey 度量单节点指纹计算。
func BenchmarkReviewGenerateProxyKey(b *testing.B) {
	node := reviewBenchNode(42)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		reviewBenchKeySink = GenerateProxyKey(node)
	}
}

// BenchmarkReviewDeduplicateNodes3000 度量 3000 节点的冷缓存去重。
func BenchmarkReviewDeduplicateNodes3000(b *testing.B) {
	tmpl := reviewBenchNodes(3000)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		nodes := reviewBenchCloneNodes(tmpl)
		b.StartTimer()
		reviewBenchNodeSink = DeduplicateNodes(nodes)
	}
}

// BenchmarkReviewRenameDuplicateNodes 度量重名唯一化（save 层落盘前必跑）。
func BenchmarkReviewRenameDuplicateNodes(b *testing.B) {
	tmpl := reviewBenchNodes(3000)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		nodes := reviewBenchCloneNodes(tmpl)
		b.StartTimer()
		RenameDuplicateNodes(nodes)
	}
}
