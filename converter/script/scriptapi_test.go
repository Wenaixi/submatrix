package script_test

import (
	"testing"

	"github.com/Wenaixi/submatrix/converter/model"
	"github.com/Wenaixi/submatrix/converter/processor"
	_ "github.com/Wenaixi/submatrix/converter/script"
)

// 官方脚本函数的完整参数表（bundle offset 2557528）：
//
//	($arguments, $options, $substore, lodash, $persistentStore, $httpClient,
//	 $notification, ProxyUtils, yaml, Buffer, b64d, b64e, DOMAIN_RESOLVERS,
//	 scriptResourceCache, flowUtils, produceArtifact, require)
//
// b64d 就是 Ct.Base64.decode，b64e 是 Ct.Base64.encode。
// 真实脚本大量用这两个处理订阅内容（订阅本身就是 base64 节点列表）。
func TestScriptBase64Helpers(t *testing.T) {
	ps := []model.Proxy{mkNode("HK-01", nil)}
	ops := []processor.Operator{{
		Type: "Script Operator",
		Args: map[string]any{"content": `
$server.encoded = b64e("hello");
$server.decoded = b64d("aGVsbG8=");
`},
	}}

	got, err := processor.Run(ps, ops)
	if err != nil {
		t.Fatalf("执行失败: %v", err)
	}
	if s, _ := got[0].Get("encoded").(string); s != "aGVsbG8=" {
		t.Fatalf("b64e(\"hello\") = %q, want aGVsbG8=", s)
	}
	if s, _ := got[0].Get("decoded").(string); s != "hello" {
		t.Fatalf("b64d(\"aGVsbG8=\") = %q, want hello", s)
	}
}

// 中文等非 ASCII 字符必须正确编码：多数实现会在 UTF-8 上踩坑
func TestScriptBase64NonASCII(t *testing.T) {
	ps := []model.Proxy{mkNode("HK-01", nil)}
	ops := []processor.Operator{{
		Type: "Script Operator",
		Args: map[string]any{"content": `
var text = "香港节点-01";
$server.roundtrip = b64d(b64e(text));
$server.ok = ($server.roundtrip === text);
`},
	}}

	got, err := processor.Run(ps, ops)
	if err != nil {
		t.Fatalf("执行失败: %v", err)
	}
	if got[0].Get("ok") != true {
		t.Fatalf("中文往返失败: %q", got[0].Get("roundtrip"))
	}
}

// 官方 Base64.decode 容忍缺失的 padding（订阅里常见）
func TestScriptBase64MissingPadding(t *testing.T) {
	ps := []model.Proxy{mkNode("HK-01", nil)}
	ops := []processor.Operator{{
		Type: "Script Operator",
		Args: map[string]any{"content": `
$server.decoded = b64d("aGVsbG8");
`},
	}}

	got, err := processor.Run(ps, ops)
	if err != nil {
		t.Fatalf("执行失败: %v", err)
	}
	if s, _ := got[0].Get("decoded").(string); s != "hello" {
		t.Fatalf("缺少 padding 时解码失败: %q", s)
	}
}

// lodash 是官方注入的完整对象，脚本常用 _.get / _.map / _.filter
func TestScriptLodashAvailable(t *testing.T) {
	ps := []model.Proxy{mkNode("HK-01", nil)}
	ops := []processor.Operator{{
		Type: "Script Operator",
		Args: map[string]any{"content": `
var arr = [{v: 1}, {v: 2}, {v: 3}];
$server.sum = lodash.sumBy(arr, "v");
$server.first = lodash.get(arr, "[0].v");
`},
	}}

	got, err := processor.Run(ps, ops)
	if err != nil {
		t.Fatalf("执行失败: %v", err)
	}
	if n, ok := toInt(got[0].Get("sum")); !ok || n != 6 {
		t.Fatalf("lodash.sumBy = %v, want 6", got[0].Get("sum"))
	}
}

// DOMAIN_RESOLVERS 是官方注入的域名解析器列表，脚本用于自定义解析
func TestScriptDomainResolversAvailable(t *testing.T) {
	ps := []model.Proxy{mkNode("HK-01", nil)}
	ops := []processor.Operator{{
		Type: "Script Operator",
		Args: map[string]any{"content": `
$server.resolverCount = (typeof DOMAIN_RESOLVERS === "object") ? DOMAIN_RESOLVERS.length : -1;
`},
	}}

	got, err := processor.Run(ps, ops)
	if err != nil {
		t.Fatalf("执行失败: %v", err)
	}
	if n, ok := toInt(got[0].Get("resolverCount")); !ok || n < 0 {
		t.Fatalf("DOMAIN_RESOLVERS 不可用: %v", got[0].Get("resolverCount"))
	}
}

// toInt 把脚本返回的数字统一成 int64，兼容 goja 的 int64 / float64 两种形态。
func toInt(v any) (int64, bool) {
	switch x := v.(type) {
	case int64:
		return x, true
	case float64:
		return int64(x), true
	case int:
		return int64(x), true
	}
	return 0, false
}
