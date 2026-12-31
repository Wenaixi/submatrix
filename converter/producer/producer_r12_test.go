package producer

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/converter/model"
	"github.com/goccy/go-yaml"
)

// TestLoonTransportFlagsAndSingleTLSName 锁定 Loon 行的 udp / fast-open 开关对所有
// 行式协议都要输出，且补开关时不能把 tls-name 写重复。
// 先能红：旧实现只有 ss 走 appendLoonCommon，ssr/trojan/vmess/vless/hysteria2 均缺两键。
func TestLoonTransportFlagsAndSingleTLSName(t *testing.T) {
	cases := []struct {
		typ         string
		extra       map[string]any
		wantTLSName int
	}{
		{"ss", map[string]any{"cipher": "aes-128-gcm", "password": "pw"}, 0},
		{"ssr", map[string]any{"cipher": "aes-256-cfb", "password": "pw", "protocol": "origin", "obfs": "plain"}, 0},
		{"trojan", map[string]any{"password": "pw", "sni": "t.example.com"}, 1},
		{"vmess", map[string]any{"uuid": "u-1", "cipher": "auto", "tls": true, "sni": "v.example.com"}, 1},
		{"vless", map[string]any{"uuid": "u-1", "tls": true, "sni": "l.example.com"}, 1},
		{"hysteria2", map[string]any{"password": "pw", "sni": "h.example.com"}, 1},
	}
	for _, c := range cases {
		m := map[string]any{
			"name": "n", "type": c.typ, "server": "1.2.3.4", "port": 443,
			"udp": true, "tfo": true,
		}
		for k, v := range c.extra {
			m[k] = v
		}
		line, ok := loonLine(model.Normalize(m))
		if !ok {
			t.Fatalf("%s 应可生成 Loon 行", c.typ)
		}
		if got := strings.Count(line, "udp=true"); got != 1 {
			t.Errorf("%s Loon 行应恰好含一次 udp=true，实际 %d 次：%q", c.typ, got, line)
		}
		if got := strings.Count(line, "fast-open=true"); got != 1 {
			t.Errorf("%s Loon 行应恰好含一次 fast-open=true，实际 %d 次：%q", c.typ, got, line)
		}
		if got := strings.Count(line, "tls-name="); got != c.wantTLSName {
			t.Errorf("%s Loon 行 tls-name 应出现 %d 次，实际 %d 次：%q", c.typ, c.wantTLSName, got, line)
		}
	}
}

// TestSurgeVmessVlessTFOAliasAndNoUDPRelay 锁定 Surge 的 vmess/vless 保留 tfo：
// 官方取键顺序是 tfo 优先、缺省才看 fast-open 别名；这两个协议自动 UDP，不得写 udp-relay。
// 先能红：旧实现 vmess/vless 分支完全不输出 tfo。
func TestSurgeVmessVlessTFOAliasAndNoUDPRelay(t *testing.T) {
	cases := []struct {
		name  string
		typ   string
		extra map[string]any
		want  bool
	}{
		{"vmess tfo=true", "vmess", map[string]any{"tfo": true}, true},
		{"vmess 缺省", "vmess", nil, false},
		{"vmess fast-open 别名", "vmess", map[string]any{"fast-open": true}, true},
		{"vmess tfo=false 压过别名", "vmess", map[string]any{"tfo": false, "fast-open": true}, false},
		{"vless tfo=true", "vless", map[string]any{"tfo": true}, true},
		{"vless fast-open 别名", "vless", map[string]any{"fast-open": true}, true},
		{"vless 缺省", "vless", nil, false},
	}
	for _, c := range cases {
		m := map[string]any{
			"name": "n", "type": c.typ, "server": "1.2.3.4", "port": 443,
			"uuid": "u-1", "udp": true,
		}
		for k, v := range c.extra {
			m[k] = v
		}
		line, ok := surgeLine(model.Normalize(m))
		if !ok {
			t.Fatalf("%s 应可生成 Surge 行", c.name)
		}
		if got := strings.Contains(line, "tfo=true"); got != c.want {
			t.Errorf("%s: tfo=true 出现=%v，期望 %v；行=%q", c.name, got, c.want, line)
		}
		if strings.Contains(line, "udp-relay") {
			t.Errorf("%s: vmess/vless 不应输出 udp-relay；行=%q", c.name, line)
		}
	}
}

// TestLoonVmessSecurityFallsBackAndMapsAliases 锁定 Loon vmess 的 cipher 字段：
// 缺省/未知回退 auto；zero 不是 Loon 认可值回退 auto；内部规范名 chacha20-poly1305
// 输出为 Loon 的 chacha20-ietf-poly1305；别名 chacha20-ietf-poly1305 保持。
// 先能红：旧实现直接写 cipherOf(p)，缺省留空、zero/未知原样透传。
func TestLoonVmessSecurityFallsBackAndMapsAliases(t *testing.T) {
	cases := []struct {
		cipher string
		want   string
	}{
		{"", "auto"},
		{"zero", "auto"},
		{"bogus-cipher", "auto"},
		{"aes-128-gcm", "aes-128-gcm"},
		{"chacha20-poly1305", "chacha20-ietf-poly1305"},
		{"chacha20-ietf-poly1305", "chacha20-ietf-poly1305"},
		{" Chacha20-Poly1305 ", "chacha20-ietf-poly1305"},
	}
	for _, c := range cases {
		m := map[string]any{
			"name": "n", "type": "vmess", "server": "1.2.3.4", "port": 443,
			"uuid": "11111111-2222-3333-4444-555555555555",
		}
		if c.cipher != "" {
			m["cipher"] = c.cipher
		}
		line, ok := loonLine(model.Normalize(m))
		if !ok {
			t.Fatalf("cipher=%q 应可生成 Loon 行", c.cipher)
		}
		fields := strings.Split(line, ",")
		if len(fields) < 5 {
			t.Fatalf("Loon vmess 行字段不足: %q", line)
		}
		if got := strings.TrimSpace(fields[3]); got != c.want {
			t.Errorf("cipher=%q: Loon 第 4 字段=%q，期望 %q；行=%q", c.cipher, got, c.want, line)
		}
	}
}

// TestVmessSecurityNormalizesIETFAlias 锁定共享 vmessSecurity 对官方别名的归一：
// chacha20-ietf-poly1305 → chacha20-poly1305，供 sing-box / Egern / URI 共用。
// 先能红：旧白名单不认该别名，会回退 auto。
func TestVmessSecurityNormalizesIETFAlias(t *testing.T) {
	p := model.Normalize(map[string]any{
		"name": "n", "type": "vmess", "server": "1.2.3.4", "port": 443,
		"uuid": "11111111-2222-3333-4444-555555555555", "cipher": "chacha20-ietf-poly1305",
	})
	if got := vmessSecurity(p); got != "chacha20-poly1305" {
		t.Fatalf("vmessSecurity 别名归一 = %q，期望 chacha20-poly1305", got)
	}
	ob, ok := toSingBoxOutbound(p)
	if !ok {
		t.Fatal("sing-box 应能表达 vmess 节点")
	}
	if ob["security"] != "chacha20-poly1305" {
		t.Errorf("sing-box vmess security = %v，期望 chacha20-poly1305", ob["security"])
	}
	obj, ok := egernProxyObject(p, sanitizeMihomoProxy(p.ToMap(), Options{}))
	if !ok {
		t.Fatal("Egern 应能表达 vmess 节点")
	}
	vm, _ := obj["vmess"].(map[string]any)
	if vm["security"] != "chacha20-poly1305" {
		t.Errorf("Egern vmess security = %v，期望 chacha20-poly1305", vm["security"])
	}
}

// TestNetworkNormalizedInURIAndEgernAndStash 锁定 networkLower 的残留收口：
// 大写/带空白的 network 在 URI 载荷、Egern transport/判据、Stash 输出里都按小写归一。
// 先能红：URI 输出原始 " WS "/"TCP"，Egern 把 " WS " 当成不可表达整条跳过，
// Stash 不补 ws-opts.path 且原样输出带空白的 network。
func TestNetworkNormalizedInURIAndEgernAndStash(t *testing.T) {
	// vmess URI: JSON net 必须是归一后的 ws
	pv := model.Normalize(map[string]any{
		"name": "n", "type": "vmess", "server": "1.2.3.4", "port": 443,
		"uuid": "11111111-2222-3333-4444-555555555555", "cipher": "auto", "network": " WS ",
	})
	vmessURI, err := vmessToURI(pv)
	if err != nil {
		t.Fatal(err)
	}
	var vmessObj map[string]any
	if err := json.Unmarshal([]byte(decodeFirstURI(t, vmessURI)), &vmessObj); err != nil {
		t.Fatalf("解析 vmess URI JSON 失败: %v", err)
	}
	if vmessObj["net"] != "ws" {
		t.Errorf("vmess URI net = %q，期望 ws", vmessObj["net"])
	}

	// vless/trojan URI: type 查询参数为 ws；大写 TCP 应省略 type
	pl := model.Normalize(map[string]any{
		"name": "n", "type": "vless", "server": "1.2.3.4", "port": 443,
		"uuid": "u-1", "tls": true, "network": " WS ",
	})
	vlessURI, err := vlessToURI(pl, "n")
	if err != nil {
		t.Fatal(err)
	}
	ug, err := url.Parse(vlessURI)
	if err != nil {
		t.Fatal(err)
	}
	if got := ug.Query().Get("type"); got != "ws" {
		t.Errorf("vless URI type = %q，期望 ws", got)
	}
	ptcp := model.Normalize(map[string]any{
		"name": "n", "type": "vless", "server": "1.2.3.4", "port": 443,
		"uuid": "u-1", "network": "TCP",
	})
	tcpURI, _ := vlessToURI(ptcp, "n")
	ut, err := url.Parse(tcpURI)
	if err != nil {
		t.Fatal(err)
	}
	if got := ut.Query().Get("type"); got != "" {
		t.Errorf("vless URI network=TCP 应省略 type，实际 %q", got)
	}
	ptr := model.Normalize(map[string]any{
		"name": "n", "type": "trojan", "server": "1.2.3.4", "port": 443,
		"password": "pw", "network": " WS ",
	})
	trojanURI := trojanToURI(ptr, "n")
	utr, err := url.Parse(trojanURI)
	if err != nil {
		t.Fatal(err)
	}
	if got := utr.Query().Get("type"); got != "ws" {
		t.Errorf("trojan URI type = %q，期望 ws", got)
	}

	// Egern: vless " WS " 必须仍被认作可表达并产出 websocket transport
	pe := model.Normalize(map[string]any{
		"name": "n", "type": "vless", "server": "1.2.3.4", "port": 443, "uuid": "u-1",
		"tls": true, "sni": "s.example.com", "network": " WS ",
		"ws-opts": map[string]any{"path": "/w", "headers": map[string]any{"Host": "w.com"}},
	})
	if !egernTransportSupported(pe) {
		t.Error("Egern 应接受 network=\" WS \" 的 vless（归一后为 ws）")
	}
	obj, ok := egernProxyObject(pe, sanitizeMihomoProxy(pe.ToMap(), Options{}))
	if !ok {
		t.Fatal("Egern 不应丢弃 network=\" WS \" 的 vless")
	}
	inner, _ := obj["vless"].(map[string]any)
	tr, _ := inner["transport"].(map[string]any)
	if _, has := tr["wss"]; !has {
		t.Errorf("Egern vless transport 应含 wss，实际 %v", inner["transport"])
	}

	// Egern: trojan " WS " 应通过传输层守卫；anytls " TCP " 应被当作 tcp 接受
	ptj := model.Normalize(map[string]any{
		"name": "n", "type": "trojan", "server": "1.2.3.4", "port": 443,
		"password": "pw", "network": " WS ",
	})
	if _, ok := egernProxyObject(ptj, sanitizeMihomoProxy(ptj.ToMap(), Options{})); !ok {
		t.Error("trojan network=\" WS \" 应被 Egern 接受并输出 ws 传输")
	}
	pa := model.Normalize(map[string]any{
		"name": "n", "type": "anytls", "server": "1.2.3.4", "port": 443,
		"password": "pw", "network": " TCP ",
	})
	if _, ok := egernProxyObject(pa, sanitizeMihomoProxy(pa.ToMap(), Options{})); !ok {
		t.Error("anytls network=\" TCP \" 应视为 tcp 被 Egern 接受")
	}
	// Egern: vless 的 flow 只在 tcp 时输出；带空白的 " TCP " 必须同样命中
	pf := model.Normalize(map[string]any{
		"name": "n", "type": "vless", "server": "1.2.3.4", "port": 443, "uuid": "u-1",
		"network": " TCP ", "flow": "xtls-rprx-vision",
	})
	fobj, ok := egernProxyObject(pf, sanitizeMihomoProxy(pf.ToMap(), Options{}))
	if !ok {
		t.Fatal("Egern 应接受 network=\" TCP \" 的 vless")
	}
	finner, _ := fobj["vless"].(map[string]any)
	if finner["flow"] != "xtls-rprx-vision" {
		t.Errorf("Egern vless network=\" TCP \" 应输出 flow，实际 %v", finner["flow"])
	}

	// Stash: " WS " 输出 normalized network=ws 且补 ws-opts.path=/；无 network 不凭空加键
	snode := stashFirstProxy(t, map[string]any{
		"name": "n", "type": "vless", "server": "1.2.3.4", "port": 443, "uuid": "u-1",
		"network": " WS ",
	})
	if snode["network"] != "ws" {
		t.Errorf("Stash 输出 network = %v，期望 ws", snode["network"])
	}
	wsopts, _ := snode["ws-opts"].(map[string]any)
	if wsopts["path"] != "/" {
		t.Errorf("Stash ws 节点应补 ws-opts.path=/, 实际 %v", snode["ws-opts"])
	}
	splain := stashFirstProxy(t, map[string]any{
		"name": "n", "type": "vless", "server": "1.2.3.4", "port": 443, "uuid": "u-1",
	})
	if _, exists := splain["network"]; exists {
		t.Errorf("无 network 的节点不应凭空出现 network 键：%v", splain["network"])
	}
	sempty := stashFirstProxy(t, map[string]any{
		"name": "n", "type": "vless", "server": "1.2.3.4", "port": 443, "uuid": "u-1",
		"network": "",
	})
	if v, exists := sempty["network"]; exists && v != "" {
		t.Errorf("显式空 network 不应被改写成别的值，实际 %v", v)
	}
}

func stashFirstProxy(t *testing.T, m map[string]any) map[string]any {
	t.Helper()
	out, err := produceStash([]model.Proxy{model.Normalize(m)}, Options{})
	if err != nil {
		t.Fatalf("Stash 输出失败: %v", err)
	}
	var doc struct {
		Proxies []map[string]any `yaml:"proxies"`
	}
	if err := yaml.Unmarshal(out, &doc); err != nil {
		t.Fatalf("Stash 输出不是合法 YAML: %v\n%s", err, out)
	}
	if len(doc.Proxies) != 1 {
		t.Fatalf("Stash 节点数=%d，期望 1；输出=%s", len(doc.Proxies), out)
	}
	return doc.Proxies[0]
}

// TestVMessURICarriesSecurityCipher 锁定 vmess URI 载荷的 scy 字段携带归一后的
// cipher（缺省/未知为 auto）。先能红：旧 obj 没有 scy，任何节点都丢加密方式。
func TestVMessURICarriesSecurityCipher(t *testing.T) {
	cases := []struct {
		cipher string
		want   string
	}{
		{"", "auto"},
		{"bogus-cipher", "auto"},
		{"aes-128-gcm", "aes-128-gcm"},
		{"chacha20-ietf-poly1305", "chacha20-poly1305"},
		{"chacha20-poly1305", "chacha20-poly1305"},
	}
	for _, c := range cases {
		m := map[string]any{
			"name": "n", "type": "vmess", "server": "1.2.3.4", "port": 443,
			"uuid": "11111111-2222-3333-4444-555555555555",
		}
		if c.cipher != "" {
			m["cipher"] = c.cipher
		}
		uri, err := vmessToURI(model.Normalize(m))
		if err != nil {
			t.Fatalf("cipher=%q: vmessToURI 失败: %v", c.cipher, err)
		}
		var obj map[string]any
		if err := json.Unmarshal([]byte(decodeFirstURI(t, uri)), &obj); err != nil {
			t.Fatalf("cipher=%q: 解析 URI JSON 失败: %v", c.cipher, err)
		}
		if obj["scy"] != c.want {
			t.Errorf("cipher=%q: scy=%v，期望 %q", c.cipher, obj["scy"], c.want)
		}
	}
}
