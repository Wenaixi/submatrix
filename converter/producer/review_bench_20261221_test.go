package producer_test

// 2026-12-21 性能基线的可复现基准（只测，不改行为）。
//
// 运行方式：
//   go test ./converter/producer/ -run '^$' -bench 'BenchmarkReview' -benchmem -count 1
//
// 输入来自已入仓的真实订阅夹具（../parser/testdata/real_free_nodes.yaml，
// 340 节点 / 10 协议），再按需复制到 3000 节点规模。

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"testing"

	"github.com/Wenaixi/submatrix/converter/model"
	"github.com/Wenaixi/submatrix/converter/parser"
	"github.com/Wenaixi/submatrix/converter/producer"
)

var reviewBenchOutput []byte

// reviewBenchProxies 用真实夹具构造 n 个节点，名字加序号保证唯一。
func reviewBenchProxies(b *testing.B, n int) []model.Proxy {
	b.Helper()
	raw, err := os.ReadFile("../parser/testdata/real_free_nodes.yaml")
	if err != nil {
		b.Fatalf("已入仓夹具缺失: %v", err)
	}
	parsed, err := parser.Parse(string(raw))
	if err != nil || len(parsed) == 0 {
		b.Fatalf("夹具解析失败: err=%v nodes=%d", err, len(parsed))
	}
	out := make([]model.Proxy, n)
	for i := 0; i < n; i++ {
		p := parsed[i%len(parsed)].Clone()
		p.Set("name", fmt.Sprintf("%s-%d", p.Name(), i))
		out[i] = p
	}
	return out
}

// BenchmarkReviewProduceRealNodes 度量四种代表性产物在 3000 节点下的成本：
// mihomo（YAML）、surge（行式）、sing-box（JSON）、URI（链接）。
func BenchmarkReviewProduceRealNodes(b *testing.B) {
	// 生产者会对不支持协议的节点逐条告警；基准里丢弃日志，
	// 否则几百行 WARN 会淹没结果行，日后也无法逐行对比基线。
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	b.Cleanup(func() { slog.SetDefault(old) })

	ps := reviewBenchProxies(b, 3000)
	opts := producer.Options{DeleteUnderscoreFields: true, IncludeUnsupportedProxy: true}
	for _, target := range []string{"mihomo", "surge", "sing-box", "URI"} {
		b.Run(target, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				out, err := producer.Produce(ps, target, opts)
				if err != nil {
					b.Fatal(err)
				}
				reviewBenchOutput = out
			}
		})
	}
}
