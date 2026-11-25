package producer_test

import (
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/converter/producer"
)

func TestProduceEgern(t *testing.T) {
	out, err := producer.Produce(mixedNodes(), "Egern", producer.Options{})
	if err != nil {
		t.Fatalf("输出失败: %v", err)
	}
	body := string(out)
	// Egern 与 Surge 同源，行式格式
	if !strings.Contains(body, "HK-01 = ss, 1.2.3.4, 443") {
		t.Fatalf("Egern 行格式错误:\n%s", body)
	}
	if !strings.Contains(body, "JP-01 = trojan, 5.6.7.8, 443") {
		t.Fatalf("Trojan 行格式错误:\n%s", body)
	}
}

func TestProduceSurgeMacOutputsMihomo(t *testing.T) {
	// 官方 SurgeMac 用 mihomo 支援 Surge 不支持的协议，因此产物是 mihomo 配置
	out, err := producer.Produce(mixedNodes(), "SurgeMac", producer.Options{DeleteUnderscoreFields: true})
	if err != nil {
		t.Fatalf("输出失败: %v", err)
	}
	body := string(out)
	if !strings.Contains(body, "proxies:") {
		t.Fatalf("SurgeMac 应输出 mihomo 配置:\n%s", body)
	}
	if !strings.Contains(body, "HK-01") {
		t.Fatalf("节点丢失:\n%s", body)
	}
}

func TestAllOfficialProducersRegistered(t *testing.T) {
	// 官方 producers/index.js 里的全部目标名都应能解析
	targets := []string{
		"qx", "QX", "QuantumultX",
		"surge", "Surge", "SurgeMac",
		"Loon", "Clash", "clash",
		"meta", "clashmeta", "clash.meta", "Clash.Meta", "ClashMeta", "mihomo", "Mihomo",
		"uri", "URI", "v2", "v2ray", "V2Ray",
		"json", "JSON", "stash", "Stash",
		"shadowrocket", "Shadowrocket", "ShadowRocket",
		"surfboard", "Surfboard",
		"singbox", "sing-box",
		"egern", "Egern",
	}
	for _, target := range targets {
		if _, err := producer.Produce(mixedNodes(), target, producer.Options{}); err != nil {
			t.Errorf("目标 %q 未注册或出错: %v", target, err)
		}
	}
}
