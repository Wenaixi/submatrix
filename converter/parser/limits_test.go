package parser_test

import (
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/converter/parser"
)

// clashDocLimit 与 converter/parser 的文档体积上限保持一致（8 MiB）。
// 外部测试包拿不到未导出常量，这里按契约固定；上限调整时同步此处。
const clashDocLimit = 8 << 20

// TestParseClashJSONRejectsOversizeInput 断言 JSON 入口与 YAML 入口同口径。
// 旧实现无体积判定，会把这份合法 JSON 正常解析成一个节点（红）。
func TestParseClashJSONRejectsOversizeInput(t *testing.T) {
	pad := strings.Repeat("a", clashDocLimit)
	in := `{"name":"big","type":"ss","server":"1.2.3.4","port":443,"cipher":"aes-128-gcm","password":"pw","pad":"` + pad + `"}`

	_, err := parser.Parse(in)
	if err == nil {
		t.Fatal("超过上限的 JSON 应当被拒绝，实际解析成功")
	}
	if !strings.Contains(err.Error(), "上限") {
		t.Fatalf("错误信息应说明体积上限: %v", err)
	}
}

// TestParseClashJSONAcceptsNormalInput 保证上限判定不误伤正常输入。
func TestParseClashJSONAcceptsNormalInput(t *testing.T) {
	in := `{"name":"n","type":"ss","server":"1.2.3.4","port":443,"cipher":"aes-128-gcm","password":"pw"}`

	ps, err := parser.Parse(in)
	if err != nil {
		t.Fatalf("正常 JSON 解析失败: %v", err)
	}
	if len(ps) != 1 {
		t.Fatalf("节点数 = %d, want 1", len(ps))
	}
}
