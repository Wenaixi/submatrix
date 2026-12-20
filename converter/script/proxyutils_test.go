package script_test

import (
	"net/http"
	"net/http/httptest"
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

// TestProxyUtilsIPMisjudge 锁定 saveconv-7：host:port/http://x/三点串不得误判。
// ProxyUtils 只在算子注入路径挂载，故与现有用例同走 processor.Run。
func TestProxyUtilsIPMisjudge(t *testing.T) {
	cases := []struct {
		server string
		wantIP bool
		wantV4 bool
	}{
		{"example.com:443", false, false},
		{"http://x", false, false},
		{"...", false, false},
		{"1.2.3", false, false},
		{"1.2.3.4", true, true},
		{"::1", true, false},
		{"2001:db8::1", true, false},
	}
	for _, tc := range cases {
		ps := []model.Proxy{mkNode("A", map[string]any{"server": tc.server})}
		ops := []processor.Operator{{
			Type: "Script Operator",
			Args: map[string]any{"content": `
if (ProxyUtils.isIP($server.server)) { $server.isip = true; }
if (ProxyUtils.isIPv4($server.server)) { $server.isv4 = true; }
`},
		}}
		got, err := processor.Run(ps, ops)
		if err != nil {
			t.Fatalf("[%s] 执行失败: %v", tc.server, err)
		}
		if got[0].GetString("isip") != "" && !tc.wantIP {
			// GetString 只对 string 字段有效，用原始 map 判布尔
		}
		m := got[0].ToMap()
		if isip, _ := m["isip"].(bool); isip != tc.wantIP {
			t.Errorf("%q isIP = %v, want %v", tc.server, isip, tc.wantIP)
		}
		if isv4, _ := m["isv4"].(bool); isv4 != tc.wantV4 {
			t.Errorf("%q isIPv4 = %v, want %v", tc.server, isv4, tc.wantV4)
		}
	}
}

// TestProxyUtilsDownloadScheme 锁定 saveconv-5 预埋：非 http/https 直接拒绝不断言网络。
func TestProxyUtilsDownloadScheme(t *testing.T) {
	for _, bad := range []string{`file:///etc/passwd`, `ftp://example.com/x`, `gopher://example.com/1`} {
		ps := []model.Proxy{mkNode("A", nil)}
		ops := []processor.Operator{{
			Type: "Script Operator",
			Args: map[string]any{"content": `
var r = ProxyUtils.download("` + bad + `");
if (r === "") { $server.note = "empty"; } else { $server.note = "nonempty:" + r; }
`},
		}}
		got, err := processor.Run(ps, ops)
		if err != nil {
			t.Fatalf("download(%s) 不应中断算子: %v", bad, err)
		}
		if got[0].GetString("note") != "empty" {
			t.Errorf("非 http/https 应返回空，note=%q", got[0].GetString("note"))
		}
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

// TestProxyUtilsDownloadRejectsPrivateTarget 锁定脚本下载的 SSRF 守卫：
// 拨号前校验已解析的 IP，本机/内网地址必须拒绝。
// 脚本内容来自订阅配置，不能让它把请求打到内网。
func TestProxyUtilsDownloadRejectsPrivateTarget(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("secret"))
	}))
	defer srv.Close()

	ps := []model.Proxy{mkNode("HK-01", nil)}
	ops := []processor.Operator{{
		Type: "Script Operator",
		Args: map[string]any{"content": `$server.got = ProxyUtils.download("` + srv.URL + `");`},
	}}
	got, err := processor.Run(ps, ops)
	if err != nil {
		t.Fatalf("执行失败: %v", err)
	}
	if s, _ := got[0].Get("got").(string); s != "" {
		t.Fatalf("本机地址应被拒绝，实际拿到 %q", s)
	}
}
