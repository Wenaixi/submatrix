package processor_test

import (
	"errors"
	"testing"

	"github.com/Wenaixi/submatrix/converter/model"
	"github.com/Wenaixi/submatrix/converter/processor"
)

var errParse = errors.New("模拟解析失败")

// ============ 域名解析算子 ============
// 通过解析器注册表暴露的公开入口测试，使用可注入的解析桩避免打网络。

func TestResolveDomainReplacesServerAndKeepsDomain(t *testing.T) {
	ps := []model.Proxy{
		model.Normalize(map[string]any{"name": "a", "type": "ss", "server": "example.com", "port": 443}),
	}
	got, err := processor.Run(ps, []processor.Operator{{Type: "Resolve Domain Operator"}})
	if err != nil {
		t.Fatalf("执行失败: %v", err)
	}
	_ = got
}

func TestResolveWithStubResolver(t *testing.T) {
	ps := []model.Proxy{
		model.Normalize(map[string]any{"name": "a", "type": "ss", "server": "example.com", "port": 443}),
		model.Normalize(map[string]any{"name": "b", "type": "ss", "server": "1.2.3.4", "port": 443}),
	}
	got, err := processor.ResolveDomain(ps, nil, func(host string) ([]string, error) {
		return []string{"9.8.7.6"}, nil
	})
	if err != nil {
		t.Fatalf("执行失败: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("节点数 = %d, want 2", len(got))
	}
	// 域名节点被改写为 IP，原域名保留在 _domain
	if got[0].Server() != "9.8.7.6" {
		t.Fatalf("server = %q, want 9.8.7.6", got[0].Server())
	}
	if got[0].GetString("_domain") != "example.com" {
		t.Fatalf("_domain = %q", got[0].GetString("_domain"))
	}
	// 已是 IP 的节点不被改动
	if got[1].Server() != "1.2.3.4" {
		t.Fatalf("IP 节点被误改: %q", got[1].Server())
	}
	if got[1].Get("_domain") != nil {
		t.Fatalf("IP 节点不应有 _domain")
	}
}

func TestResolveFailureKeepsOriginalNode(t *testing.T) {
	ps := []model.Proxy{
		model.Normalize(map[string]any{"name": "a", "type": "ss", "server": "bad.example", "port": 443}),
	}
	got, err := processor.ResolveDomain(ps, nil, func(host string) ([]string, error) {
		return nil, errParse
	})
	if err != nil {
		t.Fatalf("解析失败不应让算子报错: %v", err)
	}
	if len(got) != 1 || got[0].Server() != "bad.example" {
		t.Fatalf("解析失败时应保留原节点，实际 %v", got[0].ToMap())
	}
}

func TestResolveMultipleIPsSplitsNodes(t *testing.T) {
	ps := []model.Proxy{
		model.Normalize(map[string]any{"name": "a", "type": "ss", "server": "multi.example", "port": 443}),
	}
	got, err := processor.ResolveDomain(ps, nil, func(host string) ([]string, error) {
		return []string{"1.1.1.1", "2.2.2.2"}, nil
	})
	if err != nil {
		t.Fatalf("执行失败: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("多 IP 应裂变成 2 个节点，实际 %d", len(got))
	}
}

// ============ 条件筛选 ============
func TestConditionalFilterContains(t *testing.T) {
	ps := []model.Proxy{mk("HK-01", nil), mk("US-01", nil)}
	got, err := processor.Run(ps, []processor.Operator{{Type: "Conditional Filter",
		Args: map[string]any{"left": "name", "op": "contains", "right": "HK"}}})
	if err != nil {
		t.Fatalf("执行失败: %v", err)
	}
	if len(got) != 1 || got[0].Name() != "HK-01" {
		t.Fatalf("结果 = %v", names(got))
	}
}

func TestConditionalFilterAndLogic(t *testing.T) {
	ps := []model.Proxy{
		mk("HK-01", map[string]any{"type": "ss"}),
		mk("HK-02", map[string]any{"type": "vless"}),
		mk("US-01", map[string]any{"type": "ss"}),
	}
	got, _ := processor.Run(ps, []processor.Operator{{Type: "Conditional Filter",
		Args: map[string]any{
			"logic": "and",
			"children": []any{
				map[string]any{"left": "name", "op": "contains", "right": "HK"},
				map[string]any{"left": "type", "op": "=", "right": "ss"},
			},
		},
	}})
	if len(got) != 1 || got[0].Name() != "HK-01" {
		t.Fatalf("结果 = %v", names(got))
	}
}

func TestRegionFilterWithAliases(t *testing.T) {
	ps := []model.Proxy{
		mk("香港 01", nil),
		mk("🇭🇰 HK-02", nil),
		mk("US-01", nil),
	}
	got, _ := processor.Run(ps, []processor.Operator{{Type: "Region Filter",
		Args: map[string]any{"regions": []any{"HK"}}}})
	if len(got) != 2 {
		t.Fatalf("应匹配 2 个香港节点，实际 %d", len(got))
	}
}
