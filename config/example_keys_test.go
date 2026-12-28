package config

import (
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/goccy/go-yaml"
)

// legacyExampleKeys 是 Config 里保留、但不应要求出现在示例中的顶层键：
//   - rename-node：已被启动迁移拆成 name-blocks/散装命名字段并从配置删除；
//   - sub-store-*：Sub-Store 移除后废弃，字段仅为解析旧配置而保留；
//   - filter-regex：全局正则过滤无任何消费点，字段仅为解析旧配置而保留；
//   - timeout / use-last-result / use-history-result：已废弃（示例里仍留有说明行，
//     但测试不把它们当契约，删掉说明行也不该失败）。
var legacyExampleKeys = map[string]bool{
	"rename-node":             true,
	"filter-regex":            true,
	"sub-store-update-cron":   true,
	"sub-store-update-notify": true,
	"sub-store-port":          true,
	"sub-store-path":          true,
	"sub-store-panel-hidden":  true,
	"sub-store-sync-cron":     true,
	"sub-store-push-service":  true,
	"sub-store-produce-cron":  true,
	"timeout":                 true,
	"use-last-result":         true,
	"use-history-result":      true,
}

// TestExampleCoversConfigKeys 防止 config.yaml.example 与 Config 结构漂移。
//
// 背景：allow-private-targets、trusted-proxy-ips、mihomo-api-url 等键曾只存在于
// 结构体里，用户照示例配置永远看不到它们。示例是 go:embed 的文本，不受编译器
// 约束，只能靠测试守住。
//
// 判定「出现」允许两种形态：活动键行（key: value）与注释示例行（# key: ...），
// 但必须从行首开始（组内同名字段有缩进，不能算数）。
func TestExampleCoversConfigKeys(t *testing.T) {
	data, err := os.ReadFile("config.yaml.example")
	if err != nil {
		t.Fatalf("读取示例配置失败: %v", err)
	}
	lines := strings.Split(string(data), "\n")
	hasTopLevel := func(key string) bool {
		re := regexp.MustCompile(`^(?:#\s*)?` + regexp.QuoteMeta(key) + `\s*:`)
		for _, ln := range lines {
			if re.MatchString(ln) {
				return true
			}
		}
		return false
	}

	typ := reflect.TypeOf(Config{})
	for i := 0; i < typ.NumField(); i++ {
		f := typ.Field(i)
		key, _, _ := strings.Cut(f.Tag.Get("yaml"), ",")
		if key == "" || key == "-" || legacyExampleKeys[key] {
			continue
		}
		if !hasTopLevel(key) {
			t.Errorf("Config.%s 的顶层键 %q 未在 config.yaml.example 中出现：请补注释示例，或在 legacyExampleKeys 登记为废弃",
				f.Name, key)
		}
	}
}

// TestExampleAppriseServerDefaultEmpty 防止示例配置把通知中继默认指向第三方服务。
//
// recipient-url 里通常是 bot token、设备密钥、邮箱授权码这类凭据，
// 发送通知时整条 URL 会作为请求体 POST 到 apprise-api-server。
// 默认值必须为空串（明确的「未配置」语义），由用户显式填写自建或可信的服务地址；
// 指向任何第三方地址都会让只填了 recipient-url 的用户把凭据交给它。
func TestExampleAppriseServerDefaultEmpty(t *testing.T) {
	data, err := os.ReadFile("config.yaml.example")
	if err != nil {
		t.Fatalf("读取示例配置失败: %v", err)
	}
	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		t.Fatalf("解析示例配置失败: %v", err)
	}
	if cfg.AppriseAPIServer != "" {
		t.Errorf("apprise-api-server 默认必须为空串（未配置），实际为 %q：recipient-url 中的凭据会经该地址外发",
			cfg.AppriseAPIServer)
	}
}
