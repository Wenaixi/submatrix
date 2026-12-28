package producer

import (
	"net/url"
	"testing"

	"github.com/goccy/go-yaml"

	"github.com/Wenaixi/submatrix/converter/model"
)

// TestSingBoxSkipsUnexpressibleTransport 锁定 sc-P1：
// buildSingBoxTransport 只实现 ws/grpc/h2/httpupgrade，其余传输曾在
// toSingBoxOutbound 里静默降级成裸 TCP（节点照常输出、无任何传输字段），
// 客户端必然连不上且日志无线索。无法如实表达时必须整条跳过，
// 由 produceSingBox 统一计数告警。
func TestSingBoxSkipsUnexpressibleTransport(t *testing.T) {
	cases := []map[string]any{
		{
			"name": "xhttp", "type": "vless", "server": "1.2.3.4", "port": 443,
			"uuid": "u", "network": "xhttp",
			"xhttp-opts": map[string]any{"path": "/x"},
		},
		{
			"name": "http", "type": "vless", "server": "1.2.3.4", "port": 443,
			"uuid": "u", "network": "http",
			"http-opts": map[string]any{"path": []any{"/h"}},
		},
	}
	for _, raw := range cases {
		if got := singboxOutbounds(t, raw); len(got) != 0 {
			t.Errorf("network=%v 无法被 sing-box 如实表达，应整条跳过，实际输出 %v", raw["network"], got)
		}
	}

	// 对照组：无传输层（tcp）仍必须正常输出，修复不能把正常节点一起丢掉。
	got := singboxOutbounds(t, map[string]any{
		"name": "tcp", "type": "vless", "server": "1.2.3.4", "port": 443, "uuid": "u",
	})
	if len(got) != 1 {
		t.Fatalf("tcp 节点应正常输出 1 条，实际 %d", len(got))
	}
	if _, has := got[0]["transport"]; has {
		t.Errorf("tcp 节点不应带 transport: %v", got[0])
	}
}

// egernTrojanFields 产出单个 trojan 节点并取出它的字段对象。
func egernTrojanFields(t *testing.T, raw map[string]any) map[string]any {
	t.Helper()
	out, err := Produce([]model.Proxy{model.Normalize(raw)}, "egern", Options{DeleteUnderscoreFields: true})
	if err != nil {
		t.Fatalf("输出失败: %v", err)
	}
	var doc map[string]any
	if err := yaml.Unmarshal(out, &doc); err != nil {
		t.Fatalf("Egern 产物必须是合法 YAML: %v\n%s", err, out)
	}
	list, _ := doc["proxies"].([]any)
	if len(list) != 1 {
		t.Fatalf("节点数 = %d, want 1:\n%s", len(list), out)
	}
	item, _ := list[0].(map[string]any)
	fm, _ := item["trojan"].(map[string]any)
	if fm == nil {
		t.Fatalf("缺少 trojan 字段对象: %v", item)
	}
	return fm
}

// TestEgernTrojanHTTPTransport 锁定 sc-P2：
// trojan 守卫放行 http 传输，但分支只写 ws，http 的 method/path/Host 全部丢失，
// 节点被静默降级成 TCP。http 必须复用 egernTransport 的 http1 表达。
func TestEgernTrojanHTTPTransport(t *testing.T) {
	fm := egernTrojanFields(t, map[string]any{
		"name": "n", "type": "trojan", "server": "1.2.3.4", "port": 443, "password": "pw",
		"network":   "http",
		"http-opts": map[string]any{"method": "GET", "path": []any{"/p"}, "headers": map[string]any{"Host": "h.com"}},
	})
	tr, _ := fm["transport"].(map[string]any)
	h1, _ := tr["http1"].(map[string]any)
	if h1 == nil {
		t.Fatalf("trojan 的 http 传输未写出 http1，节点已降级为 TCP: %v", fm)
	}
	if h1["method"] != "GET" {
		t.Errorf("http1.method = %v, want GET", h1["method"])
	}
	if h1["path"] != "/p" {
		t.Errorf("http1.path = %v, want /p", h1["path"])
	}
	headers, _ := h1["headers"].(map[string]any)
	if headers["Host"] != "h.com" {
		t.Errorf("http1.headers.Host = %v, want h.com", headers["Host"])
	}
}

// TestEgernTrojanWSCaseInsensitive 锁定 sc-P2 的第二半：
// 守卫先把 network 转小写放行，写 websocket 时却用原始值精确比较，
// network=WS 的节点因此被静默丢掉 ws 传输。两处必须同口径。
func TestEgernTrojanWSCaseInsensitive(t *testing.T) {
	fm := egernTrojanFields(t, map[string]any{
		"name": "n", "type": "trojan", "server": "1.2.3.4", "port": 443, "password": "pw",
		"network": "WS",
		"ws-opts": map[string]any{"path": "/w", "headers": map[string]any{"Host": "w.com"}},
	})
	ws, _ := fm["websocket"].(map[string]any)
	if ws == nil {
		t.Fatalf("network=WS 的 trojan 丢了 websocket 传输: %v", fm)
	}
	if ws["path"] != "/w" {
		t.Errorf("websocket.path = %v, want /w", ws["path"])
	}
}

// TestSSURIUserinfoURLSafe 锁定 sc-P3：
// SIP002 规定 userinfo 用 URL 安全字母表。标准 base64 在某个 6 位组为 63 时
// 输出 '/'，拼出的 URI 会被 URL 解析器把主机端口吞进 path。
func TestSSURIUserinfoURLSafe(t *testing.T) {
	p := model.Normalize(map[string]any{
		"name": "ss", "type": "ss", "server": "1.2.3.4", "port": 443,
		"cipher": "aes-256-gcm", "password": "00?",
	})
	line, err := ssToURI(p, "ss")
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(line)
	if err != nil {
		t.Fatalf("SIP002 URI 必须可被标准 URL 解析: %v（%q）", err, line)
	}
	if u.Host != "1.2.3.4:443" {
		t.Fatalf("userinfo 含非 URL 安全字符导致主机端口丢失: host=%q path=%q line=%q", u.Host, u.Path, line)
	}
}
