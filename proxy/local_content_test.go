package proxies

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// TestLocalContentMixed 锁定本地内容多格式混写： URI 多行 + Base64 段 + YAML 片段
// 用空行分段混写在同一文本中时，FetchGroupProxies 应逐段识别、合并计数。
// （现有解析器整份选一种格式，分段合并是本地内容一路自己的语义，见
// fetchGroupLocalContent 的注释。）
func TestLocalContentMixed(t *testing.T) {
	uriLine := "ss://YWVzLTI1Ni1nY206cGFzcw@example.com:8388#local-ss-1\n"
	uriLine += "ss://YWVzLTI1Ni1nY206cGFzcw@example.com:8389#local-ss-2\n"
	b64 := base64.StdEncoding.EncodeToString([]byte("ss://YWVzLTI1Ni1nY206cGFzcw@example.com:8390#local-ss-3\n"))
	yamlFrag := "proxies:\n  - name: local-yaml-1\n    type: http\n    server: 1.1.1.1\n    port: 80\n"

	grp := config.ResolvedGroupConfig{
		Name:         "local-test",
		LocalContent: strings.ReplaceAll(uriLine+"\n\n"+b64+"\n\n"+yamlFrag, "\n", "\r\n"),
		URLs:         nil,
	}

	res, err := FetchGroupProxies(grp)
	if err != nil {
		t.Fatalf("本地内容混写拉取失败: %v", err)
	}
	nodes, rawCount := res.Nodes, res.RawCount
	if rawCount < 4 {
		t.Fatalf("原始计数应 ≥4（2 URI + 1 Base64 + 1 YAML），得到 %d, 节点=%v", rawCount, len(nodes))
	}
	names := map[string]bool{}
	for _, n := range nodes {
		if v, _ := n["name"].(string); v != "" {
			names[v] = true
		}
		if su, _ := n["sub_url"].(string); su != "local://local-test" {
			t.Fatalf("本地来源 sub_url 应为 local://local-test, 得到 %q", su)
		}
	}
	found := 0
	for _, want := range []string{"local-ss-1", "local-ss-2", "local-ss-3", "local-yaml-1"} {
		for name := range names {
			if strings.Contains(name, want) {
				found++
				break
			}
		}
	}
	if found < 3 {
		t.Fatalf("四段至少应命中 3 段，命中 %d, 名称集合=%v", found, names)
	}
}

// TestLocalContentSegmentErrorsSurfaced 回归 proxyconf-7：任一段成功不再吞其余段错误。
func TestLocalContentSegmentErrorsSurfaced(t *testing.T) {
	content := "ss://YWVzLTI1Ni1nY206cGFzcw@example.com:8388#ok-1\n\n这是无法识别的纯文本段\n"
	nodes, err := fetchGroupLocalContent(content, "local://seg-test")
	if len(nodes) == 0 {
		t.Fatalf("成功段应保留节点，err=%v", err)
	}
	if err == nil || !strings.Contains(err.Error(), "失败") {
		t.Fatalf("失败段错误必须回显，err=%v", err)
	}
	if strings.Contains(err.Error(), "这是无法识别") {
		t.Fatalf("错误只记类型与计数，不应回显正文: %v", err)
	}
	// CRLF 整份优先：单格式整份 CRLF 应直接成功
	crlf := "ss://YWVzLTI1Ni1nY206cGFzcw@example.com:8388#ok-1\r\nss://YWVzLTI1Ni1nY206cGFzcw@example.com:8389#ok-2\r\n"
	got, err := fetchGroupLocalContent(crlf, "local://seg-test")
	if err != nil || len(got) < 1 {
		t.Fatalf("CRLF 整份应成功，got %d err=%v", len(got), err)
	}
}

// TestLocalContentSingleFormatYAMLWithBlankLines 回归 P3-F8：
// 内容含空行即强制分段，后续段缺少顶层 proxies: 上下文，节点会部分丢失。
// 单格式 YAML 的空行只是排版，不能当成「多格式混写」的证据。
func TestLocalContentSingleFormatYAMLWithBlankLines(t *testing.T) {
	content := "proxies:\n" +
		"  - name: yaml-a\n    type: http\n    server: 1.1.1.1\n    port: 80\n" +
		"\n" +
		"  - name: yaml-b\n    type: http\n    server: 1.1.1.2\n    port: 81\n"

	nodes, err := fetchGroupLocalContent(content, "local://yaml-blank")
	if err != nil {
		t.Fatalf("单格式 YAML 含空行不应报错: %v", err)
	}
	if len(nodes) != 2 {
		t.Fatalf("应解析出 2 个节点，得到 %d 个: %v", len(nodes), nodes)
	}
}

// URI 列表中间的空行只是排版：同格式各段必须仍走整份解析且不丢节点。
func TestLocalContentURIsWithBlankLines(t *testing.T) {
	content := "ss://YWVzLTI1Ni1nY206cGFzcw@example.com:8388#uri-1\n\nss://YWVzLTI1Ni1nY206cGFzcw@example.com:8389#uri-2\n"
	nodes, err := fetchGroupLocalContent(content, "local://uri-blank")
	if err != nil {
		t.Fatalf("URI 列表含空行不应报错: %v", err)
	}
	if len(nodes) != 2 {
		t.Fatalf("应解析出 2 个节点，得到 %d 个: %v", len(nodes), nodes)
	}
}
