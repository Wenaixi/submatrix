package producer

import (
	"net/url"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/converter/model"
	"github.com/Wenaixi/submatrix/converter/parser"
)

func TestURI_ExtraProtocolsRoundTrip(t *testing.T) {
	cases := []model.Proxy{
		model.Normalize(map[string]any{"name": "SSR1", "type": "ssr", "server": "1.2.3.4", "port": 8388, "cipher": "aes-256-cfb", "password": "pw", "protocol": "origin", "obfs": "plain", "obfs-param": "o", "protocol-param": "p"}),
		model.Normalize(map[string]any{"name": "HY1", "type": "hysteria", "server": "hy.example.com", "port": 443, "auth-str": "auth", "sni": "hy.example.com", "up": "50", "down": "100", "skip-cert-verify": true}),
		model.Normalize(map[string]any{"name": "ANY", "type": "anytls", "server": "a.example.com", "port": 8443, "password": "pw", "sni": "a.example.com"}),
		model.Normalize(map[string]any{"name": "SOCKS", "type": "socks5", "server": "2.2.2.2", "port": 1080, "username": "u", "password": "p"}),
		model.Normalize(map[string]any{"name": "HTTP", "type": "http", "server": "3.3.3.3", "port": 8080, "username": "u", "password": "p", "tls": true}),
	}
	out, err := Produce(cases, "URI", Options{})
	if err != nil {
		t.Fatalf("Produce URI: %v", err)
	}
	text := string(out)
	for _, want := range []string{"ssr://", "hysteria://", "anytls://", "socks5://", "https://"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %s in output:\n%s", want, text)
		}
	}
	// round-trip through parser where supported
	parsed, err := parser.Parse(text)
	if err != nil {
		t.Fatalf("parse produced URI: %v", err)
	}
	if len(parsed) != len(cases) {
		t.Fatalf("parsed=%d want=%d\n%s", len(parsed), len(cases), text)
	}
	byName := map[string]model.Proxy{}
	for _, p := range parsed {
		byName[p.Name()] = p
	}
	if p := byName["SSR1"]; p.Type() != "ssr" || p.Port() != 8388 || p.GetString("password") != "pw" {
		t.Fatalf("ssr lost: %+v", p.ToMap())
	}
	if p := byName["HY1"]; p.Type() != "hysteria" || p.GetString("auth-str") != "auth" {
		t.Fatalf("hysteria lost: %+v", p.ToMap())
	}
	if p := byName["ANY"]; p.Type() != "anytls" || p.GetString("password") != "pw" {
		t.Fatalf("anytls lost: %+v", p.ToMap())
	}
	if p := byName["SOCKS"]; p.Type() != "socks5" || p.GetString("username") != "u" {
		t.Fatalf("socks5 lost: %+v", p.ToMap())
	}
	if p := byName["HTTP"]; p.Type() != "http" || p.Get("tls") != true {
		t.Fatalf("http tls lost: %+v", p.ToMap())
	}
}

func TestURI_SkipReasonClassification(t *testing.T) {
	// unsupported protocol should be classified as unsupported (no panic/empty only)
	p := model.Normalize(map[string]any{"name": "X", "type": "wireguard", "server": "1.1.1.1", "port": 1234})
	_, err := nodeToURI(p)
	if err == nil {
		t.Fatal("expected error")
	}
	if uriSkipReason(err) != "unsupported" {
		t.Fatalf("reason=%s err=%v", uriSkipReason(err), err)
	}
	// invalid server is unrepresentable via precheck; build error path classified by message
	p2 := model.Normalize(map[string]any{"name": "X", "type": "ss", "server": "1.1.1.1", "port": 1234, "cipher": "aes-128-gcm", "password": "pw"})
	u, err := nodeToURI(p2)
	if err != nil {
		t.Fatalf("ss should build: %v", err)
	}
	if _, err := url.Parse(u); err != nil {
		t.Fatalf("bad uri: %v", err)
	}
}
