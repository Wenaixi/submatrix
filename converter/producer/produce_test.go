package producer_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/goccy/go-yaml"

	"github.com/Wenaixi/submatrix/converter/model"
	"github.com/Wenaixi/submatrix/converter/producer"
)

func ssNode() []model.Proxy {
	return []model.Proxy{model.Normalize(map[string]any{
		"name": "HK-01", "type": "ss", "server": "1.2.3.4", "port": 443,
		"cipher": "aes-128-gcm", "password": "pw", "_domain": "1.2.3.4",
	})}
}

func TestProduceMihomoYAML(t *testing.T) {
	out, err := producer.Produce(ssNode(), "mihomo", producer.Options{DeleteUnderscoreFields: true})
	if err != nil {
		t.Fatalf("输出失败: %v", err)
	}
	var cfg struct {
		Proxies []map[string]any `yaml:"proxies"`
	}
	if err := yaml.Unmarshal(out, &cfg); err != nil {
		t.Fatalf("YAML 非法: %v", err)
	}
	if len(cfg.Proxies) != 1 {
		t.Fatalf("节点数 = %d", len(cfg.Proxies))
	}
	if cfg.Proxies[0]["name"] != "HK-01" {
		t.Fatalf("name = %v", cfg.Proxies[0]["name"])
	}
	if _, exists := cfg.Proxies[0]["_domain"]; exists {
		t.Fatal("_domain 应被删除")
	}
}

func TestProduceMihomoKeepsUnderscoreWhenInternal(t *testing.T) {
	out, err := producer.Produce(ssNode(), "mihomo", producer.Options{Internal: true})
	if err != nil {
		t.Fatalf("输出失败: %v", err)
	}
	if !strings.Contains(string(out), "_domain") {
		t.Fatal("internal 模式下应保留内部字段")
	}
}

func TestProduceMihomoAliases(t *testing.T) {
	for _, target := range []string{"mihomo", "Mihomo", "ClashMeta", "clash.meta", "meta"} {
		out, err := producer.Produce(ssNode(), target, producer.Options{DeleteUnderscoreFields: true})
		if err != nil {
			t.Errorf("target %s 失败: %v", target, err)
			continue
		}
		if !strings.Contains(string(out), "proxies") {
			t.Errorf("target %s 输出异常", target)
		}
	}
}

func TestProduceJSON(t *testing.T) {
	out, err := producer.Produce(ssNode(), "JSON", producer.Options{})
	if err != nil {
		t.Fatalf("输出失败: %v", err)
	}
	var nodes []map[string]any
	if err := json.Unmarshal(out, &nodes); err != nil {
		t.Fatalf("JSON 非法: %v", err)
	}
	if len(nodes) != 1 || nodes[0]["name"] != "HK-01" {
		t.Fatalf("结果 = %v", nodes)
	}
}

func TestProduceURI(t *testing.T) {
	out, err := producer.Produce(ssNode(), "URI", producer.Options{})
	if err != nil {
		t.Fatalf("输出失败: %v", err)
	}
	s := string(out)
	if !strings.HasPrefix(s, "ss://") {
		t.Fatalf("URI 前缀错误: %s", s)
	}
	if !strings.Contains(s, "1.2.3.4:443") {
		t.Fatalf("地址缺失: %s", s)
	}
}

func TestProduceBase64Decodable(t *testing.T) {
	out, err := producer.Produce(ssNode(), "Base64", producer.Options{})
	if err != nil {
		t.Fatalf("输出失败: %v", err)
	}
	// 必须是纯 base64，不能带换行
	if strings.ContainsAny(string(out), "\n\r ") {
		t.Fatalf("base64 输出含空白: %q", string(out))
	}
}

func TestProduceSingBox(t *testing.T) {
	out, err := producer.Produce(ssNode(), "sing-box", producer.Options{})
	if err != nil {
		t.Fatalf("输出失败: %v", err)
	}
	var cfg struct {
		Outbounds []map[string]any `json:"outbounds"`
	}
	if err := json.Unmarshal(out, &cfg); err != nil {
		t.Fatalf("JSON 非法: %v", err)
	}
	if len(cfg.Outbounds) != 1 {
		t.Fatalf("outbound 数 = %d", len(cfg.Outbounds))
	}
	ob := cfg.Outbounds[0]
	if ob["type"] != "shadowsocks" {
		t.Fatalf("type = %v", ob["type"])
	}
	if ob["tag"] != "HK-01" {
		t.Fatalf("tag = %v", ob["tag"])
	}
	if ob["method"] != "aes-128-gcm" {
		t.Fatalf("method = %v", ob["method"])
	}
}

func TestProduceVLESSWithWS(t *testing.T) {
	ps := []model.Proxy{model.Normalize(map[string]any{
		"name": "US-01", "type": "vless", "server": "5.6.7.8", "port": 443,
		"uuid": "uuid-x", "network": "ws", "tls": true, "servername": "a.com",
		"ws-opts": map[string]any{"path": "/ws"},
	})}
	out, err := producer.Produce(ps, "sing-box", producer.Options{})
	if err != nil {
		t.Fatalf("输出失败: %v", err)
	}
	var cfg struct {
		Outbounds []map[string]any `json:"outbounds"`
	}
	_ = json.Unmarshal(out, &cfg)
	ob := cfg.Outbounds[0]
	if ob["type"] != "vless" {
		t.Fatalf("type = %v", ob["type"])
	}
	tls, ok := ob["tls"].(map[string]any)
	if !ok || tls["server_name"] != "a.com" {
		t.Fatalf("tls = %v", ob["tls"])
	}
	tr, ok := ob["transport"].(map[string]any)
	if !ok || tr["path"] != "/ws" {
		t.Fatalf("transport = %v", ob["transport"])
	}
}

func TestProduceUnknownTarget(t *testing.T) {
	_, err := producer.Produce(ssNode(), "不存在的平台", producer.Options{})
	if err == nil {
		t.Fatal("未知目标应报错")
	}
}
