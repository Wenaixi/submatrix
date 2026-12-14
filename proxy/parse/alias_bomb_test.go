package parse

import (
	"strings"
	"testing"
)

// buildBomb 构造十叉膨胀链的别名炸弹，depth 层后对象数约 10^depth。
func buildBomb(depth int) []byte {
	var b strings.Builder
	// 第一层：a0 是 10 个元素的数组
	b.WriteString("outbounds:\n- type: ss\n  password: &a0\n")
	b.WriteString("x0: &a0 [1,2,3,4,5,6,7,8,9,10]\n")
	for i := 1; i < depth; i++ {
		b.WriteString("x")
		b.WriteString(string(rune('0' + i)))
		b.WriteString(": &a")
		b.WriteString(string(rune('0' + i)))
		b.WriteString(" [")
		for j := 0; j < 10; j++ {
			if j > 0 { b.WriteString(",") }
			b.WriteString("*a")
			b.WriteString(string(rune('0' + i - 1)))
		}
		b.WriteString("]\n")
	}
	return []byte(b.String())
}

func TestAliasBombBlocked(t *testing.T) {
	for _, depth := range []int{3, 5, 7} {
		data := buildBomb(depth)
		nodes := ParseSingBoxWithMetadata(data)
		if len(nodes) != 0 {
			t.Errorf("depth=%d 应被别名防护拦截返回 0 节点，实际 %d 个（输入 %d 字节）",
				depth, len(nodes), len(data))
		}
	}
}

// TestNumericAnchorBombBlocked 回归 PC-1：goccy 接受纯数字锚点 &1/*1 并展开，
// hasYamlAlias 只认字母时数字锚点炸弹会漏过防护。
func TestNumericAnchorBombBlocked(t *testing.T) {
	for _, data := range [][]byte{
		[]byte("outbounds:\n- type: ss\n  password: &1\nx: &1 [*1,*1,*1]\n"),
		[]byte("proxies:\n  - {name: a, type: ss, server: 1.2.3.4, port: 8388, password: *1}\n"),
	} {
		if !hasYamlAlias(data) {
			t.Errorf("数字锚点/别名应被 hasYamlAlias 检出，输入: %s", data)
		}
		if nodes := ParseSingBoxWithMetadata(data); len(nodes) != 0 {
			t.Errorf("数字锚点输入应被拦截返回 0 节点，实际 %d 个", len(nodes))
		}
	}
	// 对照：通配符域名不应误判
	if hasYamlAlias([]byte("server: *.example.com\n")) {
		t.Error("*.example.com 通配符不应被误判为别名")
	}
}

func TestNormalSingBoxStillParses(t *testing.T) {
	// 回归保护：正常的 sing-box 配置必须仍能解析
	data := []byte(`outbounds:
- type: shadowsocks
  tag: node-1
  server: 1.2.3.4
  server_port: 8388
  password: secret
  method: aes-256-gcm
`)
	nodes := ParseSingBoxWithMetadata(data)
	if len(nodes) == 0 {
		t.Fatalf("正常配置应解析出节点，实际 0 个")
	}
	if nodes[0]["server"] != "1.2.3.4" {
		t.Errorf("server 字段错误: %v", nodes[0]["server"])
	}
}
