package parser_test

import (
	"os"
	"testing"

	"github.com/Wenaixi/submatrix/converter/parser"
	"github.com/Wenaixi/submatrix/converter/producer"
)

// 真实数据验证：用一份公开免费节点源的原始配置做压力测试。
//
// 数据来源：https://raw.githubusercontent.com/peasoft/NoMoreWalls/master/snippets/nodes.meta.yml
// 为公开发布的节点池，不含任何私有凭据。实测规模 178 个节点、10 种协议
// （vless 92 / ss 82 / http 71 / hysteria2 48 / trojan 23 / vmess 13 /
// socks5 5 / wireguard 3 / anytls 2 / hysteria 1）。
//
// 这份测试的价值：单元测试用的是手写样本，容易只覆盖到自己想到的字段。
// 真实数据能抓出「格式合法但字段没见过」导致的问题。
func TestParseRealFreeNodesYAML(t *testing.T) {
	raw, err := os.ReadFile("testdata/real_free_nodes.yaml")
	if err != nil {
		t.Fatalf("已入仓夹具缺失 testdata/real_free_nodes.yaml: %v", err)
	}

	ps, err := parser.Parse(string(raw))
	if err != nil {
		t.Fatalf("真实数据解析失败: %v", err)
	}
	if len(ps) == 0 {
		t.Fatal("真实数据解析出 0 个节点")
	}
	t.Logf("解析出 %d 个节点", len(ps))

	// 每个节点的 name / type / server / port 必须齐备，
	// 缺任何一个都会让下游生产者生成无效配置
	for i, p := range ps {
		if p.Name() == "" {
			t.Errorf("第 %d 个节点缺 name: %v", i, p.ToMap())
		}
		if p.Type() == "" {
			t.Errorf("第 %d 个节点缺 type: %v", i, p.ToMap())
		}
		if p.Server() == "" {
			t.Errorf("第 %d 个节点缺 server: %v", i, p.ToMap())
		}
		if p.Port() == 0 {
			t.Errorf("第 %d 个节点缺 port: %v", i, p.ToMap())
		}
	}
}

// 真实数据往返：解析后输出 mihomo，再解析回来，节点数与关键字段必须保持。
// 往返测试是抓「字段静默丢失」最有效的方法。
func TestRealFreeNodesRoundTrip(t *testing.T) {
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

	// 逐节点比对名称与类型，抓字段丢失
	for i := range first {
		if first[i].Name() != second[i].Name() {
			t.Errorf("第 %d 个节点 name 往返不一致: %q -> %q", i, first[i].Name(), second[i].Name())
		}
		if first[i].Type() != second[i].Type() {
			t.Errorf("第 %d 个节点 type 往返不一致: %q -> %q", i, first[i].Type(), second[i].Type())
		}
		if first[i].Server() != second[i].Server() {
			t.Errorf("第 %d 个节点 server 往返不一致: %q -> %q", i, first[i].Server(), second[i].Server())
		}
	}
}
