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
		LocalContent: uriLine + "\n\n" + b64 + "\n\n" + yamlFrag,
		URLs:         nil,
	}

	nodes, rawCount, err := FetchGroupProxies(grp)
	if err != nil {
		t.Fatalf("本地内容混写拉取失败: %v", err)
	}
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
