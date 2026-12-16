package producer_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/converter/model"
	"github.com/Wenaixi/submatrix/converter/producer"
)

// TestSingBoxHTTPLikeOutbounds 锁定 saveconv-2：sing-box 必须真正产出
// http / socks outbound，而不是像此前那样静默丢协议。
func TestSingBoxHTTPLikeOutbounds(t *testing.T) {
	ps := []model.Proxy{
		model.Normalize(map[string]any{
			"name": "http-1", "type": "http", "server": "1.2.3.4", "port": 8080,
			"username": "alice", "password": "secret",
		}),
		model.Normalize(map[string]any{
			"name": "socks5-1", "type": "socks5", "server": "5.6.7.8", "port": 1080,
			"username": "bob", "password": "pw2",
		}),
		model.Normalize(map[string]any{
			"name": "ssr-1", "type": "ssr", "server": "9.9.9.9", "port": 443,
			"cipher": "aes-128-gcm", "password": "p",
		}),
	}
	out, err := producer.Produce(ps, "sing-box", producer.Options{})
	if err != nil {
		t.Fatalf("Produce 失败: %v", err)
	}
	var cfg struct {
		Outbounds []map[string]any `json:"outbounds"`
	}
	if err := json.Unmarshal(out, &cfg); err != nil {
		t.Fatalf("JSON 非法: %v", err)
	}
	if len(cfg.Outbounds) != 2 {
		t.Fatalf("outbound 数 = %d, want 2（http+socks5，ssr 跳过）: %s", len(cfg.Outbounds), out)
	}
	byTag := map[string]map[string]any{}
	for _, ob := range cfg.Outbounds {
		byTag[ob["tag"].(string)] = ob
	}
	httpOB, ok := byTag["http-1"]
	if !ok {
		t.Fatalf("缺少 http outbound: %s", out)
	}
	if httpOB["type"] != "http" || httpOB["username"] != "alice" || httpOB["password"] != "secret" {
		t.Errorf("http outbound 字段错误: %v", httpOB)
	}
	socksOB, ok := byTag["socks5-1"]
	if !ok {
		t.Fatalf("缺少 socks5 outbound: %s", out)
	}
	if socksOB["type"] != "socks" || socksOB["username"] != "bob" || socksOB["password"] != "pw2" {
		t.Errorf("socks5 outbound 字段错误（sing-box type 应为 socks）: %v", socksOB)
	}
	if strings.Contains(string(out), "ssr-1") {
		t.Errorf("不支持的 ssr 协议不应产出 outbound: %s", out)
	}
}

// TestURISkipsRealityWithoutPublicKey 锁定 saveconv-3：缺 public-key 的
// REALITY 节点必须整条跳过，不得降级成 security=tls 的 URI 行。
func TestURISkipsRealityWithoutPublicKey(t *testing.T) {
	ps := []model.Proxy{
		model.Normalize(map[string]any{
			"name": "no-pbk", "type": "vless", "server": "1.2.3.4", "port": 443,
			"uuid": "11111111-2222-3333-4444-555555555555", "tls": true,
			"reality-opts": map[string]any{"short-id": "sid1"},
		}),
		model.Normalize(map[string]any{
			"name": "plain", "type": "trojan", "server": "5.6.7.8", "port": 443,
			"password": "p",
		}),
	}
	out, err := producer.Produce(ps, "URI", producer.Options{})
	if err != nil {
		t.Fatalf("Produce 失败: %v", err)
	}
	body := string(out)
	if strings.Contains(body, "no-pbk") || strings.Contains(body, "1.2.3.4") {
		t.Errorf("缺 pbk 的 REALITY 节点应整条跳过，不得降级输出: %s", body)
	}
	if strings.Contains(body, "security=tls") && strings.Contains(body, "1.2.3.4") {
		t.Errorf("不得把 REALITY 节点降级成 security=tls 行: %s", body)
	}
	if !strings.Contains(body, "trojan://") {
		t.Fatalf("正常节点应照常输出: %s", body)
	}
}
