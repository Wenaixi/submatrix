package producer_test

import (
	"os"
	"testing"

	"github.com/Wenaixi/submatrix/converter/parser"
	"github.com/Wenaixi/submatrix/converter/producer"
)

// 用真实数据（340 节点 / 10 协议）把每个目标平台都过一遍。
//
// 目的不是断言输出完全正确（各平台格式差异大，无法自动判定），
// 而是抓两类硬失败：
//  1. 生产者返回错误或 panic
//  2. 输出为空
//
// 单元测试用的是手写小样本，覆盖不到真实数据里的冷门协议
// （anytls / wireguard / hysteria）。这里能。
func TestAllTargetsHandleRealData(t *testing.T) {
	raw, err := os.ReadFile("../parser/testdata/real_free_nodes.yaml")
	if err != nil {
		t.Fatalf("已入仓夹具缺失 ../parser/testdata/real_free_nodes.yaml: %v", err)
	}
	ps, err := parser.Parse(string(raw))
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	t.Logf("输入 %d 个节点", len(ps))

	// 覆盖官方 13 个真实平台
	targets := []string{
		"mihomo", "sing-box", "URI", "JSON", "Base64",
		"Surge", "Loon", "QX", "Stash", "Shadowrocket",
		"Surfboard", "Egern", "SurgeMac",
	}

	for _, target := range targets {
		t.Run(target, func(t *testing.T) {
			// 真实数据里有平台不支持的协议（wireguard / anytls 等），
			// 打开 IncludeUnsupportedProxy 才能完整输出；
			// 这是官方 produceOpts 里对应的开关
			out, err := producer.Produce(ps, target, producer.Options{
				DeleteUnderscoreFields:  true,
				IncludeUnsupportedProxy: true,
			})
			if err != nil {
				t.Fatalf("%s 生产者失败: %v", target, err)
			}
			if len(out) == 0 {
				t.Fatalf("%s 输出为空", target)
			}
			t.Logf("%s 输出 %d 字节", target, len(out))
		})
	}
}
