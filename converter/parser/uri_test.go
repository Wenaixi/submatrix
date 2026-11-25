package parser_test

import (
	"testing"

	"github.com/Wenaixi/submatrix/converter/parser"
)

func TestParseSSSIP002(t *testing.T) {
	// SIP002：userinfo 是 base64(method:password)，无 padding
	ps, err := parser.Parse("ss://YWVzLTEyOC1nY206cGFzcw@1.2.3.4:443#HK-01")
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(ps) != 1 {
		t.Fatalf("节点数 = %d, want 1", len(ps))
	}
	if ps[0].Type() != "ss" {
		t.Fatalf("Type = %q, want ss", ps[0].Type())
	}
	if ps[0].Server() != "1.2.3.4" {
		t.Fatalf("Server = %q", ps[0].Server())
	}
	if ps[0].Port() != 443 {
		t.Fatalf("Port = %d", ps[0].Port())
	}
	if ps[0].Name() != "HK-01" {
		t.Fatalf("Name = %q, want HK-01", ps[0].Name())
	}
	if ps[0].GetString("cipher") != "aes-128-gcm" {
		t.Fatalf("cipher = %q", ps[0].GetString("cipher"))
	}
	if ps[0].GetString("password") != "pass" {
		t.Fatalf("password = %q", ps[0].GetString("password"))
	}
}

func TestParseSSLegacyWholeBase64(t *testing.T) {
	// 旧格式：整段 base64(method:password@host:port)
	ps, err := parser.Parse("ss://YWVzLTEyOC1nY206cGFzc0AxLjIuMy40OjQ0Mw==#Legacy")
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(ps) != 1 {
		t.Fatalf("节点数 = %d", len(ps))
	}
	if ps[0].Server() != "1.2.3.4" || ps[0].Port() != 443 {
		t.Fatalf("server:port = %s:%d", ps[0].Server(), ps[0].Port())
	}
	if ps[0].Name() != "Legacy" {
		t.Fatalf("Name = %q", ps[0].Name())
	}
}

func TestParseVLESSWithWSAndTLS(t *testing.T) {
	in := "vless://uuid-1@1.2.3.4:443?type=ws&path=%2Fws&security=tls&sni=a.com&flow=xtls-rprx-vision#US-01"
	ps, err := parser.Parse(in)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	p := ps[0]
	if p.Type() != "vless" {
		t.Fatalf("Type = %q", p.Type())
	}
	if p.GetString("uuid") != "uuid-1" {
		t.Fatalf("uuid = %q", p.GetString("uuid"))
	}
	if p.GetString("network") != "ws" {
		t.Fatalf("network = %q", p.GetString("network"))
	}
	if p.GetString("servername") != "a.com" {
		t.Fatalf("servername = %q", p.GetString("servername"))
	}
	if p.Get("tls") != true {
		t.Fatalf("tls = %v, want true", p.Get("tls"))
	}
	ws := p.Get("ws-opts")
	if ws == nil {
		t.Fatal("ws-opts 缺失")
	}
	if m, ok := ws.(map[string]any); !ok || m["path"] != "/ws" {
		t.Fatalf("ws-opts = %v", ws)
	}
}

func TestParseTrojan(t *testing.T) {
	ps, err := parser.Parse("trojan://pw@1.2.3.4:443?sni=a.com&type=tcp#JP-01")
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	p := ps[0]
	if p.Type() != "trojan" {
		t.Fatalf("Type = %q", p.Type())
	}
	if p.GetString("password") != "pw" {
		t.Fatalf("password = %q", p.GetString("password"))
	}
	if p.GetString("sni") != "a.com" {
		t.Fatalf("sni = %q", p.GetString("sni"))
	}
	if p.Name() != "JP-01" {
		t.Fatalf("Name = %q", p.Name())
	}
}

func TestParseHysteria2(t *testing.T) {
	ps, err := parser.Parse("hysteria2://pw@1.2.3.4:443?sni=a.com&obfs=salamander&obfs-password=xyz#SG-01")
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	p := ps[0]
	if p.Type() != "hysteria2" {
		t.Fatalf("Type = %q", p.Type())
	}
	if p.GetString("password") != "pw" {
		t.Fatalf("password = %q", p.GetString("password"))
	}
	if p.GetString("obfs") != "salamander" {
		t.Fatalf("obfs = %q", p.GetString("obfs"))
	}
}

func TestParseVMessBase64JSON(t *testing.T) {
	// vmess 的 URI 是 base64 包裹的 JSON 对象，这里用可读 JSON 构造再编码，
	// 避免手工写 base64 串出错
	raw := `{"v":"2","ps":"VM-01","add":"1.2.3.4","port":"443","id":"uuid-x","aid":"0","net":"ws","tls":"tls","host":"a.com","path":"/v"}`
	ps, err := parser.Parse("vmess://" + b64(raw))
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	p := ps[0]
	if p.Type() != "vmess" {
		t.Fatalf("Type = %q", p.Type())
	}
	if p.GetString("uuid") != "uuid-x" {
		t.Fatalf("uuid = %q", p.GetString("uuid"))
	}
	if p.GetString("alterId") != "0" && p.Get("alterId") != 0 {
		t.Fatalf("alterId = %v", p.Get("alterId"))
	}
	if p.Name() != "VM-01" {
		t.Fatalf("Name = %q", p.Name())
	}
}

func TestParseMultiLineURIs(t *testing.T) {
	in := "ss://YWVzLTEyOC1nY206cGFzcw@1.2.3.4:443#A\nvless://uuid@5.6.7.8:443?security=tls#B"
	ps, err := parser.Parse(in)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(ps) != 2 {
		t.Fatalf("节点数 = %d, want 2", len(ps))
	}
	if ps[0].Name() != "A" || ps[1].Name() != "B" {
		t.Fatalf("names = %q, %q", ps[0].Name(), ps[1].Name())
	}
}

func TestDetectFormats(t *testing.T) {
	cases := []struct {
		in   string
		want parser.Format
	}{
		{"ss://YWVzLTEyOC1nY206cGFzcw@1.2.3.4:443#A", parser.FormatURI},
		{"proxies:\n  - {name: A, type: ss}\n", parser.FormatClashYAML},
		{"{\"name\":\"A\",\"type\":\"ss\"}", parser.FormatClashJSON},
		{"HK = ss, 1.2.3.4, 443", parser.FormatPairList},
		{"", parser.FormatUnknown},
	}
	for _, c := range cases {
		if got := parser.Detect(c.in); got != c.want {
			t.Errorf("Detect(%q) = %v, want %v", c.in, got, c.want)
		}
	}
}

func TestParseEmptyInput(t *testing.T) {
	ps, err := parser.Parse("")
	if err != nil {
		t.Fatalf("空输入不应报错: %v", err)
	}
	if len(ps) != 0 {
		t.Fatalf("空输入应返回 0 个节点，实际 %d", len(ps))
	}
}

func TestParseIgnoresCommentsAndBlanks(t *testing.T) {
	in := "# 这是注释\n\nss://YWVzLTEyOC1nY206cGFzcw@1.2.3.4:443#A\n\n"
	ps, err := parser.Parse(in)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(ps) != 1 {
		t.Fatalf("节点数 = %d, want 1", len(ps))
	}
}
