package producer_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/converter/model"
	"github.com/Wenaixi/submatrix/converter/producer"
)

// TestSingBoxSkipsRealityWithoutPublicKey 锁定 r8saveconv-1：
// sing-box reality pbk 为空整条跳过并计数（对齐 uri.go），
// 不得输出只有 enabled:true 的 reality 对象。
func TestSingBoxSkipsRealityWithoutPublicKey(t *testing.T) {
	ps := []model.Proxy{
		model.Normalize(map[string]any{
			"name": "no-pbk", "type": "vless", "server": "1.2.3.4", "port": 443,
			"uuid": "11111111-2222-3333-4444-555555555555", "tls": true,
			"reality-opts": map[string]any{"short-id": "sid1"},
		}),
		model.Normalize(map[string]any{
			"name": "plain", "type": "vless", "server": "5.6.7.8", "port": 443,
			"uuid": "22222222-3333-4444-5555-666666666666", "tls": true,
			"reality-opts": map[string]any{"public-key": "PUBKEY123", "short-id": "sid2", "spider-x": "/spider-path"},
		}),
	}
	out, err := producer.Produce(ps, "sing-box", producer.Options{})
	if err != nil {
		t.Fatalf("Produce 失败: %v", err)
	}
	body := string(out)
	if strings.Contains(body, "no-pbk") || strings.Contains(body, "1.2.3.4") {
		t.Errorf("缺 pbk 的 REALITY 节点应整条跳过: %s", body)
	}
	// 带 pbk 的节点应正常输出；spider_x 不得写入（sing-box option/tls.go
	// 没有该字段，严格解码会报 unknown field FATAL）。
	var cfg struct {
		Outbounds []map[string]any `json:"outbounds"`
	}
	if err := json.Unmarshal(out, &cfg); err != nil {
		t.Fatalf("JSON 非法: %v", err)
	}
	if len(cfg.Outbounds) != 1 {
		t.Fatalf("outbound 数 = %d, want 1（缺 pbk 的跳过）: %s", len(cfg.Outbounds), out)
	}
	tlsObj, _ := cfg.Outbounds[0]["tls"].(map[string]any)
	reality, _ := tlsObj["reality"].(map[string]any)
	if reality == nil {
		t.Fatalf("带 public-key 的节点应含 reality 对象: %s", out)
	}
	if reality["public_key"] != "PUBKEY123" {
		t.Errorf("public_key 应为 PUBKEY123，得到 %v", reality["public_key"])
	}
	if v, ok := reality["spider_x"]; ok {
		t.Errorf("sing-box reality 不得输出 spider_x（未知字段会 FATAL），得到 %v", v)
	}
}
