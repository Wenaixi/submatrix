package parser_test

import (
	"encoding/json"
	"os"
	"sort"
	"testing"

	"github.com/Wenaixi/submatrix/converter/parser"
	"github.com/Wenaixi/submatrix/converter/producer"
)

// 真实数据的深度往返验证：不只比对 name/type/server/port，
// 而是比对**全部字段**。凭据丢失（password/uuid/psk）时，
// 上一版测试仍会通过——那是最危险的情况：订阅看起来正常，
// 客户端连不上。
func TestRealFreeNodesDeepRoundTrip(t *testing.T) {
	raw, err := os.ReadFile("testdata/real_free_nodes.yaml")
	if err != nil {
		t.Fatalf("已入仓夹具缺失 testdata/real_free_nodes.yaml: %v", err)
	}

	first, err := parser.Parse(string(raw))
	if err != nil {
		t.Fatalf("首次解析失败: %v", err)
	}

	out, err := producer.Produce(first, "mihomo", producer.Options{DeleteUnderscoreFields: true})
	if err != nil {
		t.Fatalf("输出失败: %v", err)
	}

	second, err := parser.Parse(string(out))
	if err != nil {
		t.Fatalf("往返解析失败: %v", err)
	}
	if len(second) != len(first) {
		t.Fatalf("往返后节点数变化: %d -> %d", len(first), len(second))
	}

	// 逐节点逐字段比对。允许往返过程中新增的规范化字段，
	// 但不允许原有字段消失或值改变。
	for i := range first {
		a, b := first[i].ToMap(), second[i].ToMap()
		for k, av := range a {
			// 名称在往返中若被规范化（如去重加后缀）不算缺陷，
			// 这里只关注凭据类与连接类字段
			if isCosmeticField(k) {
				continue
			}
			bv, exists := b[k]
			if !exists {
				t.Errorf("第 %d 个节点(%s) 字段 %q 往返后消失", i, a["name"], k)
				continue
			}
			if !sameJSON(av, bv) {
				t.Errorf("第 %d 个节点(%s) 字段 %q 值变化: %v -> %v",
					i, a["name"], k, av, bv)
			}
		}
	}
}

// isCosmeticField 判断是否为可被规范化改写的展示性字段。
func isCosmeticField(k string) bool {
	switch k {
	case "name", "_subName", "_collectionName", "_id":
		return true
	}
	return false
}

// sameJSON 用 JSON 序列化比较两个值，规避 Go 类型差异（int vs int64 等）。
func sameJSON(a, b any) bool {
	ja, err1 := json.Marshal(normalizeForCompare(a))
	jb, err2 := json.Marshal(normalizeForCompare(b))
	if err1 != nil || err2 != nil {
		return false
	}
	return string(ja) == string(jb)
}

// normalizeForCompare 把数字统一成 float64，消除 int/int64/float64 的差异。
func normalizeForCompare(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			out[k] = normalizeForCompare(x[k])
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = normalizeForCompare(item)
		}
		return out
	case int:
		return float64(x)
	case int64:
		return float64(x)
	case uint16:
		return float64(x)
	case uint32:
		return float64(x)
	case uint64:
		return float64(x)
	}
	return v
}

// 按协议统计真实数据里各类型的节点数，便于发现「某协议全部丢失」的情况。
func TestRealFreeNodesTypeCoverage(t *testing.T) {
	raw, err := os.ReadFile("testdata/real_free_nodes.yaml")
	if err != nil {
		t.Fatalf("已入仓夹具缺失 testdata/real_free_nodes.yaml: %v", err)
	}
	ps, err := parser.Parse(string(raw))
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}

	counts := map[string]int{}
	for _, p := range ps {
		counts[p.Type()]++
	}
	// 公开节点池实测含这些协议；若某个类型解析后归零，
	// 说明该协议的支持出现了回退
	for _, want := range []string{"vless", "ss", "http", "hysteria2", "trojan", "vmess"} {
		if counts[want] == 0 {
			t.Errorf("协议 %q 解析出 0 个节点（支持回退）", want)
		}
	}
	for k, v := range counts {
		t.Logf("%s: %d", k, v)
	}
}
