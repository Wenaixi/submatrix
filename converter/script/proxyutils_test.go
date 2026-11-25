package script_test

import (
	"testing"

	"github.com/Wenaixi/submatrix/converter/model"
	"github.com/Wenaixi/submatrix/converter/processor"
	_ "github.com/Wenaixi/submatrix/converter/script"
)

// ProxyUtils.yaml 在脚本里可用
func TestProxyUtilsYAML(t *testing.T) {
	ps := []model.Proxy{mkNode("HK-01", nil)}
	ops := []processor.Operator{{
		Type: "Script Operator",
		Args: map[string]any{"content": `
var cfg = ProxyUtils.yaml.parse("name: 测试\nport: 443");
$server.name = cfg.name;
`},
	}}

	got, err := processor.Run(ps, ops)
	if err != nil {
		t.Fatalf("执行失败: %v", err)
	}
	if got[0].Name() != "测试" {
		t.Fatalf("名称 = %q, want 测试", got[0].Name())
	}
}

// ProxyUtils.getFlag / removeFlag 可用
func TestProxyUtilsFlag(t *testing.T) {
	ps := []model.Proxy{
		mkNode("🇭🇰 HK-01", nil),
		mkNode("US-01", nil),
	}
	ops := []processor.Operator{{
		Type: "Script Operator",
		Args: map[string]any{"content": `
var flag = ProxyUtils.getFlag($server.name);
if (flag) { $server.name = flag; } else { $server.name = "无旗"; }
`},
	}}

	got, _ := processor.Run(ps, ops)
	if got[0].Name() != "🇭🇰" {
		t.Fatalf("应提取到旗帜，实际 %q", got[0].Name())
	}
	if got[1].Name() != "无旗" {
		t.Fatalf("无旗帜时应走 else 分支，实际 %q", got[1].Name())
	}
}

// ProxyUtils.isIP 系列可用
func TestProxyUtilsIPChecks(t *testing.T) {
	ps := []model.Proxy{mkNode("A", map[string]any{"server": "1.2.3.4"})}
	ops := []processor.Operator{{
		Type: "Script Operator",
		Args: map[string]any{"content": `
if (ProxyUtils.isIP($server.server) && ProxyUtils.isIPv4($server.server)) {
    $server.tag = "v4";
}
`},
	}}

	got, _ := processor.Run(ps, ops)
	if got[0].GetString("tag") != "v4" {
		t.Fatalf("IPv4 判断失败: %v", got[0].ToMap())
	}
}

// ProxyUtils.parse 能在脚本里解析订阅文本
func TestProxyUtilsParse(t *testing.T) {
	ps := []model.Proxy{mkNode("A", nil)}
	ops := []processor.Operator{{
		Type: "Script Operator",
		Args: map[string]any{"content": `
var nodes = ProxyUtils.parse("ss://YWVzLTEyOC1nY206cGFzcw@5.6.7.8:443#B");
if (nodes && nodes.length > 0) { $server.name = nodes[0].name; }
`},
	}}

	got, _ := processor.Run(ps, ops)
	if got[0].Name() != "B" {
		t.Fatalf("parse 结果未生效，实际 %q", got[0].Name())
	}
}

// ProxyUtils 未实现的成员应返回 undefined 而不是抛错
func TestProxyUtilsUnimplementedIsUndefined(t *testing.T) {
	ps := []model.Proxy{mkNode("A", nil)}
	ops := []processor.Operator{{
		Type: "Script Operator",
		Args: map[string]any{"content": `
if (typeof ProxyUtils.MMDB === "undefined") { $server.note = "unimplemented"; }
`},
	}}

	got, err := processor.Run(ps, ops)
	if err != nil {
		t.Fatalf("执行失败: %v", err)
	}
	if got[0].GetString("note") != "unimplemented" {
		t.Fatalf("未实现成员应返回 undefined: %v", got[0].ToMap())
	}
}
