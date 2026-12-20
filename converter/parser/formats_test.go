package parser_test

import (
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/converter/parser"
)

func TestParseClashYAMLProxies(t *testing.T) {
	in := `proxies:
  - {name: HK-01, type: ss, server: 1.2.3.4, port: 443, cipher: aes-128-gcm, password: pw}
  - {name: US-01, type: vless, server: 5.6.7.8, port: 443, uuid: u, network: ws, tls: true, servername: a.com}
proxy-groups:
  - name: PROXY
    type: select
`
	ps, err := parser.Parse(in)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(ps) != 2 {
		t.Fatalf("节点数 = %d, want 2", len(ps))
	}
	if ps[0].Type() != "ss" || ps[0].Name() != "HK-01" {
		t.Fatalf("第一个节点 = %s / %s", ps[0].Type(), ps[0].Name())
	}
	if ps[1].Type() != "vless" {
		t.Fatalf("第二个节点 type = %s", ps[1].Type())
	}
	// 非节点字段必须被保留透传
	if ps[0].Get("cipher") != "aes-128-gcm" {
		t.Fatalf("cipher 丢失")
	}
	// ws-opts 作为嵌套 map 必须被正确保留
	ws, ok := ps[1].Get("network").(string)
	if !ok || ws != "ws" {
		t.Fatalf("network = %v", ps[1].Get("network"))
	}
}

func TestParseClashSingleProxyObject(t *testing.T) {
	in := `{name: JP-01, type: trojan, server: 1.2.3.4, port: 443, password: pw}`
	ps, err := parser.Parse(in)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(ps) != 1 {
		t.Fatalf("节点数 = %d, want 1", len(ps))
	}
	if ps[0].Type() != "trojan" {
		t.Fatalf("type = %s", ps[0].Type())
	}
}

func TestParseClashJSONWithComments(t *testing.T) {
	// JSON5 允许注释与单引号
	in := `// 注释
{"name": "A", "type": "ss", "server": "1.2.3.4", "port": 443}`
	ps, err := parser.Parse(in)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(ps) != 1 {
		t.Fatalf("节点数 = %d", len(ps))
	}
}

func TestParseLoonPairLine(t *testing.T) {
	in := "HK-01 = Shadowsocks,1.2.3.4,443,aes-128-gcm,pw,fast-open=false,udp=true"
	ps, err := parser.Parse(in)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(ps) != 1 {
		t.Fatalf("节点数 = %d", len(ps))
	}
	p := ps[0]
	if p.Type() != "ss" {
		t.Fatalf("type = %s", p.Type())
	}
	if p.Name() != "HK-01" {
		t.Fatalf("name = %s", p.Name())
	}
	if p.Get("udp") != true {
		t.Fatalf("udp = %v", p.Get("udp"))
	}
}

func TestParseSurgePairLine(t *testing.T) {
	in := "US-01 = ss, 5.6.7.8, 443, encrypt-method=aes-128-gcm, password=pw, udp-relay=true"
	ps, err := parser.Parse(in)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(ps) != 1 {
		t.Fatalf("节点数 = %d", len(ps))
	}
	p := ps[0]
	if p.Type() != "ss" {
		t.Fatalf("type = %s", p.Type())
	}
	if p.GetString("cipher") != "aes-128-gcm" {
		t.Fatalf("cipher = %s", p.GetString("cipher"))
	}
	if p.Get("udp") != true {
		t.Fatalf("udp = %v", p.Get("udp"))
	}
}

func TestParseQXPairLine(t *testing.T) {
	in := "shadowsocks=1.2.3.4:443, method=aes-128-gcm, password=pw, tag=JP-01"
	ps, err := parser.Parse(in)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(ps) != 1 {
		t.Fatalf("节点数 = %d", len(ps))
	}
	p := ps[0]
	if p.Type() != "ss" {
		t.Fatalf("type = %s", p.Type())
	}
	if p.Name() != "JP-01" {
		t.Fatalf("name = %s", p.Name())
	}
	if p.GetString("cipher") != "aes-128-gcm" {
		t.Fatalf("cipher = %s", p.GetString("cipher"))
	}
}

func TestParseBase64Subscription(t *testing.T) {
	raw := "ss://YWVzLTEyOC1nY206cGFzcw@1.2.3.4:443#A"
	in := b64(raw)
	ps, err := parser.Parse(in)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(ps) != 1 {
		t.Fatalf("节点数 = %d", len(ps))
	}
	if ps[0].Name() != "A" {
		t.Fatalf("name = %s", ps[0].Name())
	}
}

func TestParseMixedSkipsBadLines(t *testing.T) {
	in := "ss://YWVzLTEyOC1nY206cGFzcw@1.2.3.4:443#Good\nbroken://garbage\nvless://u@5.6.7.8:443?security=tls#B"
	ps, err := parser.Parse(in)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(ps) != 2 {
		t.Fatalf("应跳过坏行只留 2 个节点，实际 %d", len(ps))
	}
}

// TestParseClashYAMLSizeLimit 超过整份 unmarshal 上限的 YAML 必须被拒绝，
// 而不是整份读进内存（上限与 proxy/parse 的 fullParseMaxBytes 同口径）。
func TestParseClashYAMLSizeLimit(t *testing.T) {
	in := "proxies:\n" + strings.Repeat("# padding\n", (8<<20)/10+1)
	if _, err := parser.Parse(in); err == nil {
		t.Fatal("超大 YAML 输入应被拒绝")
	}
}
