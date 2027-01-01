package utils

import (
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// 本文件锁定 index 占位符回填与最终重名去重合并后的契约：
// 序号落在 index 块的位置上，最终名字绝不含 NUL 占位符，显式空分隔符不被改写。

func assertFinalizedNodeNames(t *testing.T, nodes []map[string]any, want []string) {
	t.Helper()
	if len(nodes) != len(want) {
		t.Fatalf("节点数 = %d, want %d", len(nodes), len(want))
	}
	for i := range want {
		got, _ := nodes[i]["name"].(string)
		if got != want[i] {
			t.Errorf("第 %d 个名字 = %q, want %q", i, got, want[i])
		}
		if strings.Contains(got, config.NameIndexPlaceholder) || strings.ContainsRune(got, '\x00') {
			t.Errorf("第 %d 个名字仍含占位符/NUL: %q", i, got)
		}
	}
}

func TestFinalizeNodeNamesResolvesIndexAtItsPosition(t *testing.T) {
	ph := config.NameIndexPlaceholder
	nodes := []map[string]any{
		{"name": "mtf" + ph + "|免费A"},
		{"name": "mtf" + ph + "|免费A"},
	}
	FinalizeNodeNames(nodes, "|")
	assertFinalizedNodeNames(t, nodes, []string{"mtf|免费A", "mtf-1|免费A"})
}

func TestFinalizeNodeNamesIndexFirstDropsLeadingSeparator(t *testing.T) {
	ph := config.NameIndexPlaceholder
	nodes := []map[string]any{
		{"name": ph + "|g"},
		{"name": ph + "|g"},
	}
	FinalizeNodeNames(nodes, "|")
	assertFinalizedNodeNames(t, nodes, []string{"g", "-1|g"})
}

func TestFinalizeNodeNamesDeduplicatesFinalNames(t *testing.T) {
	nodes := []map[string]any{
		{"name": "mtf"},
		{"name": "mtf-1"},
		{"name": "mtf"},
		{"name": "mtf"},
	}
	FinalizeNodeNames(nodes, "|")
	assertFinalizedNodeNames(t, nodes, []string{"mtf", "mtf-1", "mtf-2", "mtf-3"})
}

func TestFinalizeNodeNamesKeepsExplicitEmptySeparator(t *testing.T) {
	ph := config.NameIndexPlaceholder
	nodes := []map[string]any{
		{"name": "mtf" + ph + "免费A"},
		{"name": "mtf" + ph + "免费A"},
	}
	FinalizeNodeNames(nodes, "")
	assertFinalizedNodeNames(t, nodes, []string{"mtf免费A", "mtf-1免费A"})
}
