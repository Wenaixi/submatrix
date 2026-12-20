package parse

// 2026-12-20 性能优化的可复现基准（只测，不改行为）。
//
// 运行方式：
//   go test ./proxy/parse/ -run '^$' -bench 'BenchmarkPerf' -benchmem -count=5
//
// 每项输入都只在计时开始前构造一次，计时循环里只做被测调用。
// 时间型结果受机器负载影响，报告里的结论以多次运行的区间为准。

import (
	"bytes"
	"fmt"
	"log/slog"
	"strings"
	"testing"
)

// largeCommentData 是 9MB 的单行注释正文：不构成任何节点格式，
// 稳定地走到「超过整份解析上限 → 跳过整体解析」的守卫。
//
// 刻意用单行：行级解析器各只做一次扫描就遇到 ErrTooLong 收工，
// 别名扫描在总耗时里的占比因此最大，便于观察第 1 项的顺序调整；
// 多行真实订阅里别名扫描只占几个百分点，会被机器噪声淹没。
func largeCommentData() []byte {
	return bytes.Repeat([]byte("#"), 9<<20)
}

// BenchmarkPerfHasYamlAlias9MB 量化一次 9MB 别名扫描的成本，
// 它是第 1 项「重复扫描」的代价单位。
func BenchmarkPerfHasYamlAlias9MB(b *testing.B) {
	data := largeCommentData()
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = hasYamlAlias(data)
	}
}

// TestStreamLargeSkipsAliasScan 确定性验证第 1 项的顺序调整：
// 体积超限的数据不会做整体解析，因此不应再为它全量扫描别名字节。
//
// 观测点是日志：含别名的数据若被扫描，stream.go 会打出「含 YAML 别名」警告；
// 顺序调整后走的是「体积超过整份解析上限」分支。
// 旧代码上本用例会失败（打出的是别名警告），这正是它要守住的回归。
func TestStreamLargeSkipsAliasScan(t *testing.T) {
	data := largeCommentData()
	data = append(data, []byte("\n*x: 1\n")...) // 含别名引用，旧代码会扫描并命中

	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })

	_, _ = ParseSubscriptionDataStream(data, "https://example.com/sub", func(map[string]any) bool { return true })

	logs := buf.String()
	if strings.Contains(logs, "含 YAML 别名") {
		t.Fatalf("超限数据不应再做别名全量扫描，日志却出现别名警告:\n%s", logs)
	}
	if !strings.Contains(logs, "整份解析上限") {
		t.Fatalf("应命中体积超限分支，日志:\n%s", logs)
	}
}

// BenchmarkPerfStreamLargeSkip 走 ParseSubscriptionDataStream 的
// 「体积超限 → 跳过整体解析」路径，用来观察守卫顺序调整前后的入口总耗时。
func BenchmarkPerfStreamLargeSkip(b *testing.B) {
	data := largeCommentData()
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = ParseSubscriptionDataStream(data, "https://example.com/sub", func(map[string]any) bool { return true })
	}
}

// BenchmarkPerfYamlFlowList 覆盖 parseYamlFlowListImpl 的主循环：
// 每个 flow 条目行原先无条件 bytes.Clone，改后直接使用 scanner.Bytes()。
func BenchmarkPerfYamlFlowList(b *testing.B) {
	var sb strings.Builder
	for i := 0; i < 1000; i++ {
		fmt.Fprintf(&sb, "- {name: n%d, type: ss, server: 1.2.3.%d, port: 443, cipher: aes-256-gcm, password: p%d}\n",
			i, i%250+1, i)
	}
	data := []byte(sb.String())
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = parseYamlFlowListC(data, nil)
	}
}

// BenchmarkPerfBracketKV 覆盖 ParseBracketKVProxiesWithCounter：
// 九成行是带 :// 的链接行（必然跳过），改前每行都先转 string，改后在 []byte 上判定。
func BenchmarkPerfBracketKV(b *testing.B) {
	var sb strings.Builder
	for i := 0; i < 4000; i++ {
		if i%10 == 0 {
			fmt.Fprintf(&sb, "Node %d = ss, 1.2.3.%d, 443, cipher=aes-256-gcm, password=p%d\n", i, i%250+1, i)
		} else {
			fmt.Fprintf(&sb, "vless://uuid-%d@1.2.3.%d:443?type=ws&security=tls#node%d\n", i, i%250+1, i)
		}
	}
	data := []byte(sb.String())
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = ParseBracketKVProxiesWithCounter(data, nil)
	}
}

// BenchmarkPerfSingBoxMetadata 覆盖 ParseSingBoxWithMetadataWithCounter 的注释清洗：
// 改前每行 scanner.Text() 分配一次且 Buffer 不预分配，改后 Bytes() 写入 + Grow。
func BenchmarkPerfSingBoxMetadata(b *testing.B) {
	var sb strings.Builder
	sb.WriteString("#profile-title: bench\n#profile-update-interval: 24\n{\n  \"outbounds\": [\n")
	for i := 0; i < 1000; i++ {
		if i > 0 {
			sb.WriteString(",\n")
		}
		if i%50 == 0 {
			sb.WriteString("    # comment line\n")
		}
		fmt.Fprintf(&sb, "    {\"type\": \"ss\", \"server\": \"1.2.3.%d\", \"server_port\": 443, \"method\": \"aes-256-gcm\", \"password\": \"p%d\"}",
			i%250+1, i)
	}
	sb.WriteString("\n  ]\n}\n")
	data := []byte(sb.String())
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = ParseSingBoxWithMetadataWithCounter(data, nil)
	}
}
