package main

import (
	"reflect"
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// set 对 []string 的切分口径：只有已知的逗号列表字段才切分，
// 规则列表等含逗号的数据必须整条写入；flow 语法是通用逃生口。
func TestSetPathStringSliceCommaSemantics(t *testing.T) {
	newCfg := func() *config.Config {
		return &config.Config{Groups: []config.GroupConfig{{
			Name:          "g1",
			URLs:          []string{"https://example.com/a.yaml"},
			RuleOverrides: &config.RuleOverrides{},
		}}}
	}

	t.Run("rules 含逗号整条写入", func(t *testing.T) {
		cfg := newCfg()
		if _, err := setPath(reflect.ValueOf(cfg), "groups.0.rule-overrides.rules", "DOMAIN,example.com,DIRECT"); err != nil {
			t.Fatalf("setPath 失败: %v", err)
		}
		want := []string{"DOMAIN,example.com,DIRECT"}
		if !reflect.DeepEqual(cfg.Groups[0].RuleOverrides.Rules, want) {
			t.Errorf("rules = %v, want %v", cfg.Groups[0].RuleOverrides.Rules, want)
		}
	})

	t.Run("urls 保留逗号分隔", func(t *testing.T) {
		cfg := newCfg()
		if _, err := setPath(reflect.ValueOf(cfg), "groups.0.urls", "https://a/1.yaml,https://b/2.yaml"); err != nil {
			t.Fatalf("setPath 失败: %v", err)
		}
		want := []string{"https://a/1.yaml", "https://b/2.yaml"}
		if !reflect.DeepEqual(cfg.Groups[0].URLs, want) {
			t.Errorf("urls = %v, want %v", cfg.Groups[0].URLs, want)
		}
	})

	t.Run("flow 语法可写多元素且元素内保留逗号", func(t *testing.T) {
		cfg := newCfg()
		raw := `["DOMAIN,a,DIRECT", "MATCH,DIRECT"]`
		if _, err := setPath(reflect.ValueOf(cfg), "groups.0.rule-overrides.rules", raw); err != nil {
			t.Fatalf("setPath 失败: %v", err)
		}
		want := []string{"DOMAIN,a,DIRECT", "MATCH,DIRECT"}
		if !reflect.DeepEqual(cfg.Groups[0].RuleOverrides.Rules, want) {
			t.Errorf("rules = %v, want %v", cfg.Groups[0].RuleOverrides.Rules, want)
		}
	})

	t.Run("空值清空", func(t *testing.T) {
		cfg := newCfg()
		if _, err := setPath(reflect.ValueOf(cfg), "groups.0.urls", ""); err != nil {
			t.Fatalf("setPath 失败: %v", err)
		}
		if len(cfg.Groups[0].URLs) != 0 {
			t.Errorf("空值应清空，实际 %v", cfg.Groups[0].URLs)
		}
	})
}
