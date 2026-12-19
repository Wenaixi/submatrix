package producer

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"github.com/goccy/go-yaml"

	"github.com/Wenaixi/submatrix/converter/model"
)

// TestR6MihomoShortIDNumericToString：mihomo 走 ToMap 透传，裸数字 short-id
// 必须转成字符串；同时不得改动 Proxy 底层共享的 reality-opts（同批其它格式还要用）。
func TestR6MihomoShortIDNumericToString(t *testing.T) {
	p := model.Normalize(map[string]any{
		"name": "r6-sid", "type": "vless", "server": "1.2.3.4", "port": 443,
		"uuid":               "11111111-1111-1111-1111-111111111111",
		"reality-opts":       map[string]any{"public-key": "pk", "short-id": uint64(1234)},
		"client-fingerprint": "chrome",
	})
	out, err := Produce([]model.Proxy{p}, "mihomo", Options{})
	if err != nil {
		t.Fatalf("Produce: %v", err)
	}
	var doc map[string]any
	if err := yaml.Unmarshal(out, &doc); err != nil {
		t.Fatalf("产物不是合法 YAML: %v\n%s", err, out)
	}
	arr, _ := doc["proxies"].([]any)
	if len(arr) != 1 {
		t.Fatalf("应产出 1 个节点，got %d\n%s", len(arr), out)
	}
	ro, _ := arr[0].(map[string]any)["reality-opts"].(map[string]any)
	sid, ok := ro["short-id"].(string)
	if !ok || sid != "1234" {
		t.Fatalf("short-id 应为字符串 \"1234\"，got %T %v\n%s", ro["short-id"], ro["short-id"], out)
	}
	// 源 Proxy 的嵌套 map 不得被改写。
	src, _ := p.Get("reality-opts").(map[string]any)
	if _, isStr := src["short-id"].(string); isStr {
		t.Fatalf("producer 不得改写共享的 reality-opts，got %T", src["short-id"])
	}
}

// TestR6URIIPv6ZoneEscaped：IPv6 zone 在 URI 里必须是 %25，否则 url.Parse 失败。
func TestR6URIIPv6ZoneEscaped(t *testing.T) {
	p := model.Normalize(map[string]any{
		"name": "zone", "type": "trojan", "server": "fe80::1%eth0", "port": 443, "password": "p",
	})
	out, err := Produce([]model.Proxy{p}, "URI", Options{})
	if err != nil {
		t.Fatalf("Produce: %v", err)
	}
	line := strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0])
	if !strings.Contains(line, "%25eth0") {
		t.Fatalf("zone 的 %% 应转义为 %%25，got %q", line)
	}
	if _, err := url.Parse(line); err != nil {
		t.Fatalf("url.Parse 应成功，got %v（%q）", err, line)
	}
}

// TestR6SingBoxAlterIDOnlyWhenNormalized：alterId 缺失时不写 null，
// 归一成 int 时原样输出。
func TestR6SingBoxAlterIDOnlyWhenNormalized(t *testing.T) {
	base := map[string]any{
		"name": "vm", "type": "vmess", "server": "1.2.3.4", "port": 443,
		"uuid": "11111111-1111-1111-1111-111111111111",
	}
	findVmess := func(t *testing.T, out []byte) map[string]any {
		t.Helper()
		var doc map[string]any
		if err := json.Unmarshal(out, &doc); err != nil {
			t.Fatalf("产物不是合法 JSON: %v\n%s", err, out)
		}
		arr, _ := doc["outbounds"].([]any)
		for _, e := range arr {
			m, _ := e.(map[string]any)
			if m["type"] == "vmess" {
				return m
			}
		}
		t.Fatalf("未找到 vmess outbound: %s", out)
		return nil
	}

	out, err := Produce([]model.Proxy{model.Normalize(base)}, "sing-box", Options{})
	if err != nil {
		t.Fatalf("Produce: %v", err)
	}
	if ob := findVmess(t, out); ob["alter_id"] != nil {
		t.Fatalf("alterId 缺失时不应写 alter_id，got %v", ob["alter_id"])
	}

	withAid := map[string]any{}
	for k, v := range base {
		withAid[k] = v
	}
	withAid["alterId"] = 64
	out, err = Produce([]model.Proxy{model.Normalize(withAid)}, "sing-box", Options{})
	if err != nil {
		t.Fatalf("Produce: %v", err)
	}
	if ob := findVmess(t, out); ob["alter_id"] != float64(64) {
		t.Fatalf("alter_id 应为 64，got %v", ob["alter_id"])
	}
}
