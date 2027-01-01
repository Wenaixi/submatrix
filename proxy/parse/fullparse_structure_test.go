package parse

import (
	"strings"
	"testing"
)

// 替换 yamlUnmarshalFull 为计数替身并转发原解析，测试结束还原。
func withCountingYAMLUnmarshal(t *testing.T) *int {
	t.Helper()
	orig := yamlUnmarshalFull
	calls := 0
	yamlUnmarshalFull = func(data []byte, v interface{}) error {
		calls++
		return orig(data, v)
	}
	t.Cleanup(func() { yamlUnmarshalFull = orig })
	return &calls
}

// TestFullParseSkipsUnstructuredText 纯文本不是结构化配置，整体解析应被跳过；
// 行级兜底的失败计数与未知格式错误必须原样保留（PF-3）。
func TestFullParseSkipsUnstructuredText(t *testing.T) {
	calls := withCountingYAMLUnmarshal(t)
	nodes, failed, err := ParseSubscriptionDataWithCounter(
		[]byte("plain text, not a subscription\nsecond line"),
		"https://example.invalid/sub",
		NewFailCounter(),
	)
	if *calls != 0 {
		t.Fatalf("非结构化纯文本不应触发整体 YAML 解析，实际调用 %d 次", *calls)
	}
	if len(nodes) != 0 {
		t.Fatalf("纯文本不应产出节点，实际 %d 个", len(nodes))
	}
	if failed != 1 {
		t.Fatalf("纯文本应保留行级兜底失败计数 1，实际 %d", failed)
	}
	if err == nil {
		t.Fatal("纯文本仍应返回未知格式错误，不能被短路伪造成成功")
	}
}

// TestStructuredEmptyStillUsesFullParse 结构化空文件仍走整体解析，锁住判据没有过宽。
func TestStructuredEmptyStillUsesFullParse(t *testing.T) {
	calls := withCountingYAMLUnmarshal(t)
	nodes, _, err := ParseSubscriptionDataWithCounter(
		[]byte("proxies: []"),
		"https://example.invalid/sub",
		NewFailCounter(),
	)
	if *calls == 0 {
		t.Fatal("结构化空列表应走整体 YAML 解析，实际未调用")
	}
	if len(nodes) != 0 {
		t.Fatalf("proxies: [] 不应产出节点，实际 %d 个", len(nodes))
	}
	if err != nil {
		t.Fatalf("proxies: [] 不应报错，实际 %v", err)
	}
}

// TestMalformedStructuredStillReportsYAML 结构化坏文档仍走整体解析并保留未知格式包装。
func TestMalformedStructuredStillReportsYAML(t *testing.T) {
	calls := withCountingYAMLUnmarshal(t)
	nodes, _, err := ParseSubscriptionDataWithCounter(
		[]byte("proxies:\n  - [bad"),
		"https://example.invalid/sub",
		NewFailCounter(),
	)
	if *calls == 0 {
		t.Fatal("结构化坏文档应仍进入整体 YAML 解析，实际未调用")
	}
	if len(nodes) != 0 {
		t.Fatalf("结构化坏文档不应产出节点，实际 %d 个", len(nodes))
	}
	if err == nil {
		t.Fatal("结构化坏文档应返回错误，实际 nil")
	}
	if !strings.HasPrefix(err.Error(), "未知格式") {
		t.Fatalf("结构化坏文档错误应保持未知格式包装语义，实际 %q", err.Error())
	}
}
