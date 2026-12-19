package config

import (
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

// legacyExampleKeys 是 Config 里保留、但不应要求出现在示例中的顶层键：
//   - rename-node：已被启动迁移拆成 name-blocks/散装命名字段并从配置删除；
//   - sub-store-*：Sub-Store 移除后废弃，字段仅为解析旧配置而保留；
//   - timeout / use-last-result / use-history-result：已废弃（示例里仍留有说明行，
//     但测试不把它们当契约，删掉说明行也不该失败）。
var legacyExampleKeys = map[string]bool{
	"rename-node":             true,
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
