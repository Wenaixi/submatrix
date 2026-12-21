package parse

// 2026-12-21 性能基线的可复现基准（只测，不改行为）。
//
// 运行方式：
//   go test ./proxy/parse/ -run '^$' -bench 'BenchmarkReview' -benchmem -count 1
//
// 输入在计时开始前构造一次，并先用一次真实解析确认格式被识别：
// 基准若落在错误分支上，数字再漂亮也没有意义。

import (
	"encoding/base64"
	"fmt"
	"strings"
	"testing"
)

// reviewURILines 生成 n 行混合协议的节点链接，贴近免费订阅的真实构成：
// vless / ss / trojan / hysteria2 / vmess 各占五分之一。
func reviewURILines(n int) []byte {
	var sb strings.Builder
	sb.Grow(n * 120)
	for i := 0; i < n; i++ {
		host := fmt.Sprintf("1.%d.%d.%d", i/250%250, i%250, i%7+1)
		switch i % 5 {
		case 0:
			fmt.Fprintf(&sb, "vless://uuid-%d@%s:443?type=ws&security=tls&sni=node%d.example.com&path=%%2Fws#vless-%d\n", i, host, i%50, i)
		case 1:
			cred := base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf("aes-256-gcm:pw-%d", i)))
			fmt.Fprintf(&sb, "ss://%s@%s:8388#ss-%d\n", cred, host, i)
		case 2:
			fmt.Fprintf(&sb, "trojan://pw-%d@%s:443?sni=t%d.example.com#trojan-%d\n", i, host, i%50, i)
		case 3:
			fmt.Fprintf(&sb, "hysteria2://pw-%d@%s:443?sni=h%d.example.com&insecure=1#hy2-%d\n", i, host, i%50, i)
		default:
			vm := fmt.Sprintf(`{"v":"2","ps":"vmess-%d","add":"%s","port":"443","id":"uuid-%d","aid":"0","net":"ws","type":"none","host":"v%d.example.com","path":"/","tls":"tls"}`, i, host, i, i%50)
			fmt.Fprintf(&sb, "vmess://%s\n", base64.StdEncoding.EncodeToString([]byte(vm)))
		}
	}
	return []byte(sb.String())
}

// reviewBase64Subscription 是整份 base64 编码的订阅，最常见的分发形态。
func reviewBase64Subscription(n int) []byte {
	raw := reviewURILines(n)
	return []byte(base64.StdEncoding.EncodeToString(raw))
}

// reviewClashYAML 生成 n 个 ss 节点的 Clash/Mihomo 配置。
func reviewClashYAML(n int) []byte {
	var sb strings.Builder
	sb.Grow(n * 140)
	sb.WriteString("proxies:\n")
	for i := 0; i < n; i++ {
		fmt.Fprintf(&sb, "  - name: \"🇭🇰HK²_%d|免费A\"\n    type: ss\n    server: 10.%d.%d.%d\n    port: %d\n    cipher: aes-256-gcm\n    password: pw-%d\n    udp: true\n",
			i, i/250%250, i%250, i%7+1, 8000+i%2000, i)
	}
	return []byte(sb.String())
}

// reviewSanityParse 在计时前确认输入真能解析出节点。
func reviewSanityParse(b *testing.B, data []byte, want int) {
	b.Helper()
	nodes, err := ParseSubscriptionData(data, "https://bench.example/sub")
	if err != nil {
		b.Fatalf("基准输入解析失败: %v", err)
	}
	if len(nodes) < want/2 {
		b.Fatalf("基准输入只解析出 %d 个节点（期望约 %d），说明测的是错误分支", len(nodes), want)
	}
}

// BenchmarkReviewParseBase64URIs 覆盖整份 base64 链接订阅的非流式入口。
func BenchmarkReviewParseBase64URIs(b *testing.B) {
	data := reviewBase64Subscription(3000)
	reviewSanityParse(b, data, 3000)
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := ParseSubscriptionData(data, "https://bench.example/sub"); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkReviewParseClashYAML 覆盖 Clash YAML 的非流式入口。
func BenchmarkReviewParseClashYAML(b *testing.B) {
	data := reviewClashYAML(3000)
	reviewSanityParse(b, data, 3000)
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := ParseSubscriptionData(data, "https://bench.example/sub"); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkReviewParseStreamClashYAML 覆盖检测主链实际使用的流式入口。
func BenchmarkReviewParseStreamClashYAML(b *testing.B) {
	data := reviewClashYAML(3000)
	got := 0
	stats, err := ParseSubscriptionDataStream(data, "https://bench.example/sub", func(map[string]any) bool {
		got++
		return true
	})
	if err != nil {
		b.Fatalf("流式入口基准输入解析失败: %v", err)
	}
	if got < 1500 {
		b.Fatalf("流式入口只产出 %d 个节点，说明测的是错误分支（stats=%v）", got, stats)
	}
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = ParseSubscriptionDataStream(data, "https://bench.example/sub", func(map[string]any) bool { return true })
	}
}
