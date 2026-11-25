package producer_test

import (
	"strings"
	"testing"

	"github.com/goccy/go-yaml"

	"github.com/Wenaixi/submatrix/converter/model"
	"github.com/Wenaixi/submatrix/converter/parser"
	"github.com/Wenaixi/submatrix/converter/producer"
)

func TestProduceStash(t *testing.T) {
	out, err := producer.Produce(ssNode(), "Stash", producer.Options{DeleteUnderscoreFields: true})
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

func TestProduceStashFiltersUnsupported(t *testing.T) {
	ps := []model.Proxy{
		model.Normalize(map[string]any{"name": "ok", "type": "ss", "server": "1.2.3.4", "port": 443}),
		model.Normalize(map[string]any{"name": "bad", "type": "未知名协议", "server": "1.2.3.4", "port": 443}),
	}
	out, err := producer.Produce(ps, "Stash", producer.Options{})
	if err != nil {
		t.Fatalf("输出失败: %v", err)
	}
	body := string(out)
	if strings.Contains(body, "bad") {
		t.Fatalf("不支持的协议应被过滤: %s", body)
	}
	if !strings.Contains(body, "ok") {
		t.Fatalf("支持的协议应保留: %s", body)
	}

	// IncludeUnsupportedProxy 时全部保留
	out2, _ := producer.Produce(ps, "Stash", producer.Options{IncludeUnsupportedProxy: true})
	if !strings.Contains(string(out2), "bad") {
		t.Fatalf("开启 includeUnsupportedProxy 后应保留全部: %s", string(out2))
	}
}

func TestProduceSurge(t *testing.T) {
	out, err := producer.Produce(ssNode(), "Surge", producer.Options{})
	if err != nil {
		t.Fatalf("输出失败: %v", err)
	}
	line := strings.TrimSpace(string(out))
	if !strings.HasPrefix(line, "HK-01 = ss, 1.2.3.4, 443") {
		t.Fatalf("Surge 行格式错误: %s", line)
	}
	if !strings.Contains(line, "encrypt-method=aes-128-gcm") {
		t.Fatalf("缺少 encrypt-method: %s", line)
	}
	if !strings.Contains(line, "password=pw") {
		t.Fatalf("缺少 password: %s", line)
	}
}

// 最强证据：Surge 输出能被本项目的解析器读回来，节点信息不丢。
func TestSurgeRoundTripThroughOwnParser(t *testing.T) {
	proxies := []model.Proxy{
		model.Normalize(map[string]any{
			"name": "HK-01", "type": "ss", "server": "1.2.3.4", "port": 443,
			"cipher": "aes-128-gcm", "password": "pw", "udp": true,
		}),
		model.Normalize(map[string]any{
			"name": "JP-01", "type": "trojan", "server": "5.6.7.8", "port": 443,
			"password": "sec", "sni": "a.com",
		}),
	}

	out, err := producer.Produce(proxies, "Surge", producer.Options{})
	if err != nil {
		t.Fatalf("输出失败: %v", err)
	}

	back, err := parser.Parse(string(out))
	if err != nil {
		t.Fatalf("回读失败: %v", err)
	}
	if len(back) != 2 {
		t.Fatalf("回读节点数 = %d, want 2\n输出:\n%s", len(back), string(out))
	}
	if back[0].Name() != "HK-01" || back[0].Server() != "1.2.3.4" || back[0].Port() != 443 {
		t.Fatalf("SS 节点回读失真: %v", back[0].ToMap())
	}
	if back[0].GetString("cipher") != "aes-128-gcm" {
		t.Fatalf("cipher 回读失真: %v", back[0].GetString("cipher"))
	}
	if back[1].Type() != "trojan" || back[1].Name() != "JP-01" {
		t.Fatalf("Trojan 节点回读失真: %v", back[1].ToMap())
	}
	if back[1].GetString("sni") != "a.com" {
		t.Fatalf("sni 回读失真: %q", back[1].GetString("sni"))
	}
}

func TestProduceSurgeSkipsUnsupported(t *testing.T) {
	ps := []model.Proxy{
		model.Normalize(map[string]any{"name": "good", "type": "trojan", "server": "1.2.3.4", "port": 443, "password": "p"}),
		model.Normalize(map[string]any{"name": "bad", "type": "未知协议", "server": "1.2.3.4", "port": 443}),
	}
	out, _ := producer.Produce(ps, "Surge", producer.Options{})
	if strings.Contains(string(out), "bad") {
		t.Fatalf("不支持的协议应跳过: %s", string(out))
	}
	if !strings.Contains(string(out), "good") {
		t.Fatalf("支持的协议应保留: %s", string(out))
	}
}
