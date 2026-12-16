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
			if j > 0 {
				b.WriteString(",")
			}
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
	// 对照：引号内的通配符域名不应误判（未引号的 *.example.com 按 YAML 语义就是别名节点，保守口径命中）
	if hasYamlAlias([]byte("server: \"*.example.com\"\n")) {
		t.Error("*.example.com 通配符不应被误判为别名")
	}
}

// TestHasYamlAliasSkipsQuotedAndComment 回归 r8proxyconf-1/r8proxyconf-3：
// 双引号/单引号标量内的 * 与 # 注释里的 * 不误判；真别名仍命中；
// 首字符保守口径： &.a/*！ 命中，&!x（goccy 报错标点）不误杀。
func TestHasYamlAliasSkipsQuotedAndComment(t *testing.T) {
	falseCases := []string{
		"name: \" *x\"\n",
		"name: ' *x'\n",
		"# *note\nname: a\n",
		"name: plain # *note\n",
		"name: a*b\n",
		"name: 星*节点\n",
		"server: '*.example.com'\n",
		"name: &!x foo\n",
		"a: &!x 1\nb: *!x\n",
	}
	for _, s := range falseCases {
		if hasYamlAlias([]byte(s)) {
			t.Errorf("不应判别名: %q", s)
		}
	}
	trueCases := []string{
		"a: &x {b: 1}\nc: {<<: *x}\n",
		"a: &.a [1,2]\nc: {<<: *.a}\n",
		"a: *！x\n",
		"name: &x v\ntype: *x\n",
	}
	for _, s := range trueCases {
		if !hasYamlAlias([]byte(s)) {
			t.Errorf("应判别名: %q", s)
		}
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
