package save

// 2026-12-20 第一波性能优化的语义回归：
// 优化只允许省掉重复劳动，不允许改变产物口径。两处最容易改坏的语义在这里固化。

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"github.com/goccy/go-yaml"

	"github.com/Wenaixi/submatrix/config"
)

// TestFetchAnyDedupesSameURLAndClient 固化第 4 项：
// ghproxy 不可用时 WarpURL 返回原地址，两次 attempt 的 client 与 URL 完全相同，
// 去重键必须能认出它们，不能因为 label 不同而各拉一次。
func TestFetchAnyDedupesSameURLAndClient(t *testing.T) {
	if config.GlobalConfig == nil {
		config.GlobalConfig = &config.Config{}
	}
	orig := *config.GlobalConfig
	oldLog := slog.Default()
	t.Cleanup(func() {
		*config.GlobalConfig = orig
		slog.SetDefault(oldLog)
	})
	var buf bytes.Buffer
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	const target = "http://127.0.0.1:1/none"
	if _, err := fetchAny(target, target); err == nil {
		t.Fatal("目标不可达，fetchAny 应当返回错误")
	}
	got := strings.Count(buf.String(), "拉取失败，尝试下一策略")
	if got != 2 {
		t.Fatalf("同一 URL 同一 client 只应尝试 2 次（GithubProxy 与裸直连去重），实际 %d 次；日志:\n%s", got, buf.String())
	}
}

// TestStripAndSanitizeHistoryMatchesTwoStep 固化第 1 项重构的语义：
// 合并成一趟后的结果必须与旧的两步（先 strip 再 sanitize）逐字节一致。
// 覆盖非字符串标量、[]byte、嵌套 map、map[string]string、[]map 与内部下划线键。
func TestStripAndSanitizeHistoryMatchesTwoStep(t *testing.T) {
	opts := stripOptions{keepSubURLAndScore: true, keepRawName: true}
	src := map[string]any{
		"name":          "🇭🇰HK²_1|免费A",
		"raw_name":      "🇭🇰HK_1",
		"type":          "vless",
		"server":        "example.com",
		"port":          443,
		"password":      12345,        // 非字符串 → sanitize 要转成 "12345"
		"network":       []byte("ws"), // []byte → string
		"_state":        "alive",
		"_state_reason": "测试",
		"skipped":       true,
		"group_proxy":   "http://127.0.0.1:10801",
		"sub_url":       "https://sub.example.com/link",
		"history_score": "12.5",
		"ws-opts": map[string]any{
			"path":    []byte("/ws"),
			"headers": map[string]string{"Host": "example.com"},
			"_secret": "x",
		},
		"alpn": []string{"h2", "http/1.1"},
		"extra": []map[string]any{
			{"k": []byte("v"), "_drop": 1},
		},
	}
	want, err := yaml.Marshal(sanitizeProxyForYAML(stripInternalStateOpts(src, opts)))
	if err != nil {
		t.Fatalf("旧两步序列化失败: %v", err)
	}
	got, err := yaml.Marshal(stripAndSanitizeProxyForYAML(src, opts))
	if err != nil {
		t.Fatalf("合并一趟序列化失败: %v", err)
	}
	if !bytes.Equal(want, got) {
		t.Fatalf("合并后的口径与旧两步不一致:\nwant:\n%s\ngot:\n%s", want, got)
	}
}
