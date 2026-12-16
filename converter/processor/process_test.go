package processor_test

import (
	"maps"
	"testing"

	"github.com/Wenaixi/submatrix/converter/model"
	"github.com/Wenaixi/submatrix/converter/processor"
)

func mk(name string, extra map[string]any) model.Proxy {
	m := map[string]any{"name": name, "type": "ss", "server": "1.2.3.4", "port": 443}
	maps.Copy(m, extra)
	return model.Normalize(m)
}

func TestRegexFilter(t *testing.T) {
	ps := []model.Proxy{
		mk("HK-01", nil),
		mk("US-01", nil),
		mk("HK-02", nil),
	}
	got, err := processor.Run(ps, []processor.Operator{{Type: "Regex Filter", Args: map[string]any{"regex": "^HK"}}})
	if err != nil {
		t.Fatalf("执行失败: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("节点数 = %d, want 2", len(got))
	}
	if got[0].Name() != "HK-01" || got[1].Name() != "HK-02" {
		t.Fatalf("names = %q, %q", got[0].Name(), got[1].Name())
	}
}

func TestRegexDiscard(t *testing.T) {
	ps := []model.Proxy{mk("HK-01", nil), mk("US-01", nil)}
	got, _ := processor.Run(ps, []processor.Operator{{Type: "Discard Regex", Args: map[string]any{"regex": "US"}}})
	if len(got) != 1 || got[0].Name() != "HK-01" {
		t.Fatalf("结果 = %v", names(got))
	}
}

// TestRegexRenameDeleteEmptyPattern 锁定 saveconv-6：空 pattern 原样返回，
// 不得走 Compile("") 把名字逐字插污染（潜伏P2，接线前已补）。
func TestRegexRenameDeleteEmptyPattern(t *testing.T) {
	ps := []model.Proxy{mk("HK", nil)}
	for _, typ := range []string{"Regex Rename Operator", "Regex Delete Operator"} {
		got, err := processor.Run(ps, []processor.Operator{{Type: typ, Args: map[string]any{}}})
		if err != nil {
			t.Fatalf("[%s] 空 pattern 应原样返回而非报错: %v", typ, err)
		}
		if len(got) != 1 || got[0].Name() != "HK" {
			t.Fatalf("[%s] 空 pattern 不得污染名字，得到 %q", typ, names(got))
		}
	}
}

func TestTypeFilterKeep(t *testing.T) {
	ps := []model.Proxy{
		mk("a", map[string]any{"type": "ss"}),
		mk("b", map[string]any{"type": "vless"}),
	}
	got, _ := processor.Run(ps, []processor.Operator{{Type: "Type Filter", Args: map[string]any{"keepTypes": []any{"vless"}}}})
	if len(got) != 1 || got[0].Type() != "vless" {
		t.Fatalf("结果 = %v", names(got))
	}
}

func TestUselessFilterRemovesIncomplete(t *testing.T) {
	ps := []model.Proxy{
		mk("完整的", nil),
		model.Normalize(map[string]any{"name": "缺端口", "type": "ss", "server": "1.2.3.4"}),
		model.Normalize(map[string]any{"name": "缺地址", "type": "ss", "port": 443}),
	}
	got, _ := processor.Run(ps, []processor.Operator{{Type: "Useless Filter"}})
	if len(got) != 1 || got[0].Name() != "完整的" {
		t.Fatalf("结果 = %v", names(got))
	}
}

func TestRegexRename(t *testing.T) {
	ps := []model.Proxy{mk("HK-01", nil)}
	got, _ := processor.Run(ps, []processor.Operator{{Type: "Regex Rename Operator",
		Args: map[string]any{"pattern": "HK", "replacement": "HongKong"}}})
	if got[0].Name() != "HongKong-01" {
		t.Fatalf("name = %q", got[0].Name())
	}
}

func TestRegexDelete(t *testing.T) {
	ps := []model.Proxy{mk("HK-01-测试", nil)}
	got, _ := processor.Run(ps, []processor.Operator{{Type: "Regex Delete Operator",
		Args: map[string]any{"pattern": "-测试"}}})
	if got[0].Name() != "HK-01" {
		t.Fatalf("name = %q", got[0].Name())
	}
}

func TestSortAscDesc(t *testing.T) {
	ps := []model.Proxy{mk("c", nil), mk("a", nil), mk("b", nil)}
	asc, _ := processor.Run(ps, []processor.Operator{{Type: "Sort Operator", Args: map[string]any{"order": "asc"}}})
	if names(asc)[0] != "a" || names(asc)[2] != "c" {
		t.Fatalf("升序失败: %v", names(asc))
	}
	desc, _ := processor.Run(ps, []processor.Operator{{Type: "Sort Operator", Args: map[string]any{"order": "desc"}}})
	if names(desc)[0] != "c" || names(desc)[2] != "a" {
		t.Fatalf("降序失败: %v", names(desc))
	}
}

func TestSortRandomKeepsCount(t *testing.T) {
	ps := []model.Proxy{mk("a", nil), mk("b", nil), mk("c", nil), mk("d", nil)}
	got, _ := processor.Run(ps, []processor.Operator{{Type: "Sort Operator", Args: map[string]any{"order": "random"}}})
	if len(got) != 4 {
		t.Fatalf("随机排序不应丢节点，实际 %d", len(got))
	}
}

func TestHandleDuplicateRename(t *testing.T) {
	ps := []model.Proxy{
		mk("X", map[string]any{"server": "1.1.1.1", "port": 443}),
		mk("X", map[string]any{"server": "1.1.1.1", "port": 443}),
		mk("Y", nil),
	}
	got, _ := processor.Run(ps, []processor.Operator{{Type: "Handle Duplicate Operator",
		Args: map[string]any{"action": "rename"}}})
	if len(got) != 3 {
		t.Fatalf("重命名模式不应删节点，实际 %d", len(got))
	}
	if got[0].Name() != "X" {
		t.Fatalf("第一个应保持 X，实际 %q", got[0].Name())
	}
	if got[1].Name() == "X" {
		t.Fatalf("第二个重复节点应被重命名，实际仍是 X")
	}
}

func TestHandleDuplicateDelete(t *testing.T) {
	ps := []model.Proxy{
		mk("X", map[string]any{"server": "1.1.1.1", "port": 443}),
		mk("X", map[string]any{"server": "1.1.1.1", "port": 443}),
	}
	got, _ := processor.Run(ps, []processor.Operator{{Type: "Handle Duplicate Operator",
		Args: map[string]any{"action": "delete"}}})
	if len(got) != 1 {
		t.Fatalf("删除模式应只剩 1 个，实际 %d", len(got))
	}
}

func TestQuickSetting(t *testing.T) {
	ps := []model.Proxy{mk("a", nil)}
	got, _ := processor.Run(ps, []processor.Operator{{Type: "Quick Setting Operator",
		Args: map[string]any{"udp": true, "tfo": true, "skip-cert-verify": true}}})
	m := got[0].ToMap()
	if m["udp"] != true || m["tfo"] != true || m["skip-cert-verify"] != true {
		t.Fatalf("属性未全部写入: %v", m)
	}
}

func TestFlagOperatorAdd(t *testing.T) {
	ps := []model.Proxy{mk("HK-01", nil)}
	got, _ := processor.Run(ps, []processor.Operator{{Type: "Flag Operator",
		Args: map[string]any{"mode": "add", "flag": "🇭🇰"}}})
	if !startsWith(got[0].Name(), "🇭🇰") {
		t.Fatalf("旗帜未添加: %q", got[0].Name())
	}
}

func TestFlagOperatorRemove(t *testing.T) {
	ps := []model.Proxy{mk("🇭🇰 HK-01", nil)}
	got, _ := processor.Run(ps, []processor.Operator{{Type: "Flag Operator",
		Args: map[string]any{"mode": "remove"}}})
	if startsWith(got[0].Name(), "🇭🇰") {
		t.Fatalf("旗帜未移除: %q", got[0].Name())
	}
}

func TestRegexSort(t *testing.T) {
	ps := []model.Proxy{mk("US-01", nil), mk("HK-01", nil), mk("JP-01", nil)}
	got, _ := processor.Run(ps, []processor.Operator{{Type: "Regex Sort Operator",
		Args: map[string]any{"keywords": []any{"HK", "JP", "US"}}}})
	if names(got)[0] != "HK-01" || names(got)[1] != "JP-01" || names(got)[2] != "US-01" {
		t.Fatalf("顺序 = %v", names(got))
	}
}

func TestUnknownOperatorPassesThrough(t *testing.T) {
	ps := []model.Proxy{mk("a", nil), mk("b", nil)}
	got, err := processor.Run(ps, []processor.Operator{{Type: "尚未实现的算子"}})
	if err != nil {
		t.Fatalf("未知算子不应报错: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("未知算子应透传全部节点，实际 %d", len(got))
	}
}

func TestChainedOperators(t *testing.T) {
	ps := []model.Proxy{mk("US-01", nil), mk("HK-02", nil), mk("HK-01", nil)}
	ops := []processor.Operator{
		{Type: "Regex Filter", Args: map[string]any{"regex": "^HK"}},
		{Type: "Sort Operator", Args: map[string]any{"order": "asc"}},
	}
	got, _ := processor.Run(ps, ops)
	if len(got) != 2 {
		t.Fatalf("节点数 = %d", len(got))
	}
	if names(got)[0] != "HK-01" || names(got)[1] != "HK-02" {
		t.Fatalf("链式处理顺序 = %v", names(got))
	}
}

func names(ps []model.Proxy) []string {
	out := make([]string, len(ps))
	for i, p := range ps {
		out[i] = p.Name()
	}
	return out
}

func startsWith(s, prefix string) bool {
	return len(s) >= len(prefix) && s[:len(prefix)] == prefix
}
