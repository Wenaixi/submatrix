package producer_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/converter/model"
	"github.com/Wenaixi/submatrix/converter/producer"
)

// S6：numeric sid 转字符串、map sid 整跳、pbk 数值整跳。
func TestR2S6NumericSid(t *testing.T) {
	nodes := []model.Proxy{model.Normalize(map[string]any{
		"name": "v1", "type": "vless", "server": "1.2.3.4", "port": 443, "uuid": "u",
		"tls": true, "security": "reality",
		"reality-opts": map[string]any{"public-key": "PUBKEY", "short-id": uint64(1234)},
	})}
	out, err := producer.Produce(nodes, "sing-box", producer.Options{DeleteUnderscoreFields: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `"short_id": "1234"`) {
		t.Fatalf("short-id 数值应输出 1234，得到:\n%s", out)
	}
	uriOut, _ := producer.Produce(nodes, "uri", producer.Options{})
	if !strings.Contains(string(uriOut), "sid=1234") {
		t.Fatalf("URI sid 数值应输出 1234，得到:\n%s", uriOut)
	}
	// sid 为 map：R3-07 统一口径为整条跳过（与 singbox/uri/mihomo 一致）
	bad := []model.Proxy{model.Normalize(map[string]any{
		"name": "v2", "type": "vless", "server": "1.2.3.4", "port": 443, "uuid": "u",
		"tls": true, "security": "reality",
		"reality-opts": map[string]any{"public-key": "PUBKEY", "short-id": map[string]any{"a": "b"}},
	})}
	out2, _ := producer.Produce(bad, "sing-box", producer.Options{DeleteUnderscoreFields: true})
	var doc struct {
		Outbounds []map[string]any `json:"outbounds"`
	}
	_ = json.Unmarshal(out2, &doc)
	if len(doc.Outbounds) != 0 {
		t.Fatalf("sing-box sid map：非法 short-id 应整条跳过，outbounds=%d out=%s", len(doc.Outbounds), out2)
	}
	// URI 侧 sid map 同样整条跳过
	uri2, _ := producer.Produce(bad, "uri", producer.Options{})
	if strings.Contains(string(uri2), "v2") || strings.Contains(string(uri2), "sid=") {
		t.Fatalf("URI sid map 应整条跳过，得到:\n%s", uri2)
	}
}

// S7：plugin 空白两格式同去留；tls 字符串整跳。
func TestR2S7PluginWhitespaceAndTLSString(t *testing.T) {
	base := map[string]any{
		"name": "s1", "type": "ss", "server": "1.2.3.4", "port": 8388,
		"cipher": "aes-128-gcm", "password": "pw", "plugin": " obfs ",
		"plugin-opts": map[string]any{"mode": "tls", "host": "cdn.example.com"},
	}
	nodes := []model.Proxy{model.Normalize(base)}
	sb, _ := producer.Produce(nodes, "sing-box", producer.Options{DeleteUnderscoreFields: true})
	if !strings.Contains(string(sb), "obfs-local") {
		t.Fatalf("sing-box plugin=' obfs ' 应按 obfs 处理，得到:\n%s", sb)
	}
	uri, _ := producer.Produce(nodes, "uri", producer.Options{})
	if !strings.Contains(string(uri), "obfs-local") {
		t.Fatalf("URI plugin=' obfs ' 应按 obfs 处理，得到:\n%s", uri)
	}
	// tls="true" 字符串整跳（singbox/uri 均不产出该节点）
	bad := []model.Proxy{model.Normalize(map[string]any{
		"name": "s2", "type": "ss", "server": "1.2.3.4", "port": 8388,
		"cipher": "aes-128-gcm", "password": "pw", "plugin": "v2ray-plugin",
		"plugin-opts": map[string]any{"mode": "websocket", "host": "cdn.example.com", "tls": "true"},
	})}
	sb2, _ := producer.Produce(bad, "sing-box", producer.Options{DeleteUnderscoreFields: true})
	if strings.Contains(string(sb2), "s2") {
		t.Fatalf("tls 字符串 sing-box 应整跳，得到:\n%s", sb2)
	}
	uri2, _ := producer.Produce(bad, "uri", producer.Options{})
	if strings.Contains(string(uri2), "v2ray-plugin") {
		t.Fatalf("tls 字符串 URI 应整跳，得到:\n%s", uri2)
	}
}

// S8：example.com:443:extra 六格式整跳、IPv6 保留。
func TestR2S8ServerMultiColon(t *testing.T) {
	bad := []model.Proxy{model.Normalize(map[string]any{
		"name": "bad1", "type": "ss", "server": "example.com:443:extra", "port": 8388,
		"cipher": "aes-128-gcm", "password": "pw",
	})}
	for _, target := range []string{"sing-box", "mihomo", "surge", "loon", "qx", "uri"} {
		out, _ := producer.Produce(bad, target, producer.Options{DeleteUnderscoreFields: true})
		if strings.Contains(string(out), "example.com") {
			t.Errorf("[%s] example.com:443:extra 应整跳，得到:\n%s", target, out)
		}
	}
	good := []model.Proxy{model.Normalize(map[string]any{
		"name": "v6", "type": "ss", "server": "2001:db8::1", "port": 8388,
		"cipher": "aes-128-gcm", "password": "pw",
	})}
	out, _ := producer.Produce(good, "sing-box", producer.Options{DeleteUnderscoreFields: true})
	if !strings.Contains(string(out), "2001:db8::1") {
		t.Fatalf("裸 IPv6 应保留，得到:\n%s", out)
	}
}

// S3 窄口：singbox []any 内的 map[string]string 元素 _键被剥、正常 host 保留。
func TestR2S3SingboxSliceMapStringStripped(t *testing.T) {
	// alpn 原样透传进 tls 对象，是 []any 内异型 map 的真实落点。
	nodes := []model.Proxy{model.Normalize(map[string]any{
		"name": "n1", "type": "vless", "server": "1.2.3.4", "port": 443, "uuid": "u",
		"tls":  true,
		"alpn": []any{map[string]string{"host": "h.example.com", "_x": "gone"}},
	})}
	out, _ := producer.Produce(nodes, "sing-box", producer.Options{DeleteUnderscoreFields: true})
	if strings.Contains(string(out), "_x") {
		t.Fatalf("sing-box []any 内 map[string]string _x 应被剥，得到:\n%s", out)
	}
}

// S3 producer 侧：mihomo headers map[string]string 含 _键被剥。
func TestR2S3MihomoHeadersUnderscoreStripped(t *testing.T) {
	nodes := []model.Proxy{model.Normalize(map[string]any{
		"name": "n1", "type": "vless", "server": "1.2.3.4", "port": 443, "uuid": "u",
		"ws-opts": map[string]any{"path": "/ws", "headers": map[string]string{"Host": "h.example.com", "_x": "gone"}},
	})}
	out, _ := producer.Produce(nodes, "mihomo", producer.Options{DeleteUnderscoreFields: true})
	if strings.Contains(string(out), "_x") {
		t.Fatalf("mihomo headers _x 应被剥，得到:\n%s", out)
	}
	if !strings.Contains(string(out), "h.example.com") {
		t.Fatalf("正常 Host 应保留，得到:\n%s", out)
	}
}
