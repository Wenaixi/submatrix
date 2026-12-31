package config

import (
	"reflect"
	"testing"
)

// TestEffectiveGroups 锁定「对外可见的生效组」的判据：
// 显式 groups 与 ResolveAllGroups 同口径；旧配置仅 sub-urls 非空时含 default；
// 零配置（无 groups 且 sub-urls 全空/空白）返回空，不凭空多出可分享的 default。
func TestEffectiveGroups(t *testing.T) {
	explicit := Config{Groups: []GroupConfig{{Name: "g1", URLs: []string{"https://a.example/x"}}}}
	if got, want := EffectiveGroups(explicit), ResolveAllGroups(explicit); !reflect.DeepEqual(got, want) {
		t.Fatalf("显式 groups 应与 ResolveAllGroups 同结果，got=%+v want=%+v", got, want)
	}

	legacy := Config{SubUrls: []string{" https://a.example/x ", "", "  "}}
	got := EffectiveGroups(legacy)
	if len(got) != 1 || got[0].Name != "default" {
		t.Fatalf("仅 sub-urls 的旧配置应返回 1 个 default 组，实际 %+v", got)
	}
	if !reflect.DeepEqual(got[0].URLs, []string{"https://a.example/x"}) {
		t.Fatalf("default 的 URLs 应经 filterCleanUrls 清洗，实际 %v", got[0].URLs)
	}

	for name, cfg := range map[string]Config{
		"零配置":       {},
		"sub-urls 全空白": {SubUrls: []string{"", "  "}},
	} {
		if got := EffectiveGroups(cfg); len(got) != 0 {
			t.Errorf("%s 不应暴露 default 组，实际 %+v", name, got)
		}
	}

	// 用户显式命名的 default 组属于真实配置，不能被按名字过滤。
	namedDefault := Config{Groups: []GroupConfig{{Name: "default"}}}
	if got := EffectiveGroups(namedDefault); len(got) != 1 || got[0].Name != "default" {
		t.Fatalf("显式 default 组应按显式分支返回，实际 %+v", got)
	}
}
