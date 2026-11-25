package producer_test

import (
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/converter/model"
	"github.com/Wenaixi/submatrix/converter/parser"
	"github.com/Wenaixi/submatrix/converter/producer"
)

func mixedNodes() []model.Proxy {
	return []model.Proxy{
		model.Normalize(map[string]any{
			"name": "HK-01", "type": "ss", "server": "1.2.3.4", "port": 443,
			"cipher": "aes-128-gcm", "password": "pw", "udp": true,
		}),
		model.Normalize(map[string]any{
			"name": "JP-01", "type": "trojan", "server": "5.6.7.8", "port": 443,
			"password": "sec", "sni": "a.com",
		}),
	}
}

func TestProduceLoon(t *testing.T) {
	out, err := producer.Produce(mixedNodes(), "Loon", producer.Options{})
	if err != nil {
		t.Fatalf("输出失败: %v", err)
	}
	body := string(out)
	if !strings.Contains(body, "HK-01 = Shadowsocks,1.2.3.4,443,aes-128-gcm,pw") {
		t.Fatalf("SS 行格式错误:\n%s", body)
	}
	if !strings.Contains(body, "JP-01 = Trojan,5.6.7.8,443,sec") {
		t.Fatalf("Trojan 行格式错误:\n%s", body)
	}
	if !strings.Contains(body, "sni=a.com") {
		t.Fatalf("Trojan 缺 sni:\n%s", body)
	}
}

// Loon 输出能被自家解析器读回
func TestLoonRoundTrip(t *testing.T) {
	out, err := producer.Produce(mixedNodes(), "Loon", producer.Options{})
	if err != nil {
		t.Fatalf("输出失败: %v", err)
	}
	back, err := parser.Parse(string(out))
	if err != nil {
		t.Fatalf("回读失败: %v", err)
	}
	if len(back) != 2 {
		t.Fatalf("回读节点数 = %d\n输出:\n%s", len(back), string(out))
	}
	if back[0].Name() != "HK-01" || back[0].Server() != "1.2.3.4" || back[0].Port() != 443 {
		t.Fatalf("SS 回读失真: %v", back[0].ToMap())
	}
	if back[0].GetString("cipher") != "aes-128-gcm" {
		t.Fatalf("cipher 回读失真: %q", back[0].GetString("cipher"))
	}
	if back[1].Type() != "trojan" || back[1].Name() != "JP-01" {
		t.Fatalf("Trojan 回读失真: %v", back[1].ToMap())
	}
	if back[1].GetString("sni") != "a.com" {
		t.Fatalf("sni 回读失真: %q", back[1].GetString("sni"))
	}
}

func TestProduceQX(t *testing.T) {
	out, err := producer.Produce(mixedNodes(), "QX", producer.Options{})
	if err != nil {
		t.Fatalf("输出失败: %v", err)
	}
	body := string(out)
	if !strings.Contains(body, "shadowsocks=1.2.3.4:443") {
		t.Fatalf("SS 行格式错误:\n%s", body)
	}
	if !strings.Contains(body, "method=aes-128-gcm") {
		t.Fatalf("缺 method:\n%s", body)
	}
	if !strings.Contains(body, "tag=HK-01") {
		t.Fatalf("缺 tag:\n%s", body)
	}
	if !strings.Contains(body, "trojan=5.6.7.8:443") {
		t.Fatalf("Trojan 行格式错误:\n%s", body)
	}
}

// QX 输出能被自家解析器读回
func TestQXRoundTrip(t *testing.T) {
	out, err := producer.Produce(mixedNodes(), "QX", producer.Options{})
	if err != nil {
		t.Fatalf("输出失败: %v", err)
	}
	back, err := parser.Parse(string(out))
	if err != nil {
		t.Fatalf("回读失败: %v", err)
	}
	if len(back) != 2 {
		t.Fatalf("回读节点数 = %d\n输出:\n%s", len(back), string(out))
	}
	if back[0].Type() != "ss" || back[0].Name() != "HK-01" {
		t.Fatalf("SS 回读失真: %v", back[0].ToMap())
	}
	if back[0].GetString("cipher") != "aes-128-gcm" {
		t.Fatalf("cipher 回读失真: %q", back[0].GetString("cipher"))
	}
	if back[1].Type() != "trojan" || back[1].Name() != "JP-01" {
		t.Fatalf("Trojan 回读失真: %v", back[1].ToMap())
	}
}

func TestProduceQXAliases(t *testing.T) {
	for _, target := range []string{"QX", "qx", "QuantumultX"} {
		out, err := producer.Produce(mixedNodes(), target, producer.Options{})
		if err != nil {
			t.Errorf("target %s 失败: %v", target, err)
			continue
		}
		if !strings.Contains(string(out), "shadowsocks=") {
			t.Errorf("target %s 输出异常", target)
		}
	}
}
