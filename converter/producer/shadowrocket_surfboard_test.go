package producer_test

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/goccy/go-yaml"

	"github.com/Wenaixi/submatrix/converter/model"
	"github.com/Wenaixi/submatrix/converter/parser"
	"github.com/Wenaixi/submatrix/converter/producer"
)

// mustNormalize 是测试用的节点构造辅助。
func mustNormalize(m map[string]any) model.Proxy {
	return model.Normalize(m)
}

func TestProduceShadowrocket(t *testing.T) {
	out, err := producer.Produce(mixedNodes(), "Shadowrocket", producer.Options{})
	if err != nil {
		t.Fatalf("输出失败: %v", err)
	}
	body := string(out)
	if !strings.HasPrefix(body, "ss://") {
		t.Fatalf("Shadowrocket 输出应为 URI 列表:\n%s", body)
	}
	if !strings.Contains(body, "trojan://") {
		t.Fatalf("缺少 trojan 行:\n%s", body)
	}

	// 能被自家解析器读回
	back, err := parser.Parse(body)
	if err != nil {
		t.Fatalf("回读失败: %v", err)
	}
	if len(back) != 2 {
		t.Fatalf("回读节点数 = %d", len(back))
	}
}

func TestProduceShadowrocketBase64(t *testing.T) {
	out, err := producer.Produce(mixedNodes(), "ShadowrocketBase64", producer.Options{})
	if err != nil {
		t.Fatalf("输出失败: %v", err)
	}
	fresh := strings.TrimSpace(string(out))
	if strings.ContainsAny(fresh, "\n\r") {
		t.Fatalf("base64 输出不应含换行")
	}

	// 解码后应能解析出节点
	decoded, err := base64.StdEncoding.DecodeString(fresh)
	if err != nil {
		t.Fatalf("产物不是合法 base64: %v", err)
	}
	back, err := parser.Parse(string(decoded))
	if err != nil {
		t.Fatalf("解码后解析失败: %v", err)
	}
	if len(back) != 2 {
		t.Fatalf("解码后节点数 = %d", len(back))
	}
}

func TestProduceSurfboard(t *testing.T) {
	out, err := producer.Produce(mixedNodes(), "Surfboard", producer.Options{DeleteUnderscoreFields: true})
	if err != nil {
		t.Fatalf("输出失败: %v", err)
	}
	var cfg struct {
		Proxies []map[string]any `yaml:"proxies"`
	}
	if err := yaml.Unmarshal(out, &cfg); err != nil {
		t.Fatalf("YAML 非法: %v", err)
	}
	if len(cfg.Proxies) != 2 {
		t.Fatalf("节点数 = %d", len(cfg.Proxies))
	}
	if cfg.Proxies[0]["name"] != "HK-01" {
		t.Fatalf("name = %v", cfg.Proxies[0]["name"])
	}
}

func TestProduceSurfboardFiltersUnsupported(t *testing.T) {
	ps := append(mixedNodes(),
		// ssr 不在 Surfboard 支持列表里
		mustNormalize(map[string]any{"name": "ssr-node", "type": "ssr", "server": "9.9.9.9", "port": 443}),
	)
	out, _ := producer.Produce(ps, "Surfboard", producer.Options{})
	if strings.Contains(string(out), "ssr-node") {
		t.Fatalf("不支持的 ssr 应被过滤:\n%s", string(out))
	}
}
