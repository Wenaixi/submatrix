package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// GLUE-S1：官方示例配置里大量「键存在、值全被注释」的条目（node-type: 等）
// 解析为 null，而对应结构体字段（[]string，无 omitempty）Marshal 必为 []。
// 二者语义等价，保存不得因此被判类型不符而整份拒绝。
func TestSetOnExampleConfigSucceeds(t *testing.T) {
	example, err := os.ReadFile(filepath.Join("..", "..", "config", "config.yaml.example"))
	if err != nil {
		t.Fatalf("读取示例配置失败: %v", err)
	}
	p := writeTempConfig(t, string(example))
	captureExit(t)
	if got := runCLI([]string{"subctl", "--config", p, "set", "listen-port", ":18200"}); got != 0 {
		t.Fatalf("以示例配置为输入执行 set 应成功，退出码 %d", got)
	}
	cfg, err := loadConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ListenPort != ":18200" {
		t.Errorf("listen-port 未写入，得到 %q", cfg.ListenPort)
	}
}

// GLUE-S2：set 整体替换 map 字段时，旧条目是用户本次显式丢弃的，
// 不是结构体不认识的未知键，不能因此中止保存。
func TestSetReplacingMapFieldSucceeds(t *testing.T) {
	body := "listen-port: ':8199'\n" +
		"api-key: 'k1234567890'\n" +
		"proxy-server-nameserver-policy:\n" +
		"  a.example: 1.1.1.1\n" +
		"  b.example: 2.2.2.2\n" +
		"groups:\n" +
		"  - name: g1\n" +
		"    urls: ['https://example.com/a.yaml']\n"

	// 未声明为 set 目标时，map 旧键仍按未知键拦截：豁免不能放宽成全局。
	base := &config.Config{
		ListenPort:                 ":8199",
		APIKey:                     "k1234567890",
		ProxyServerNameserverPolicy: map[string]any{"c.example": "3.3.3.3"},
		Groups:                     []config.GroupConfig{{Name: "g1", URLs: []string{"https://example.com/a.yaml"}}},
	}
	unknown, err := unknownNestedKeys([]byte(body), base)
	if err != nil {
		t.Fatalf("未豁免时不应报类型错误: %v", err)
	}
	if len(unknown) == 0 {
		t.Error("未豁免时 map 旧键应报未知键，否则守护被放宽成全局")
	}

	p := writeTempConfig(t, body)
	captureExit(t)
	if got := runCLI([]string{"subctl", "--config", p, "set", "proxy-server-nameserver-policy", `{"c.example": "3.3.3.3"}`}); got != 0 {
		t.Fatalf("替换 map 字段应成功，退出码 %d", got)
	}
	cfg, err := loadConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := cfg.ProxyServerNameserverPolicy["a.example"]; ok {
		t.Error("旧 map 条目应被整体替换")
	}
	if got := cfg.ProxyServerNameserverPolicy["c.example"]; got != "3.3.3.3" {
		t.Errorf("新 map 条目未写入，得到 %v", got)
	}
}
