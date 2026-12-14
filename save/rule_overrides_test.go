package save

import (
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

func overrideGrp() config.ResolvedGroupConfig {
	config.GlobalConfig = &config.Config{PublicURL: "https://sub.example.com", SubscriptionKey: "k", APIKey: "a"}
	return config.ResolvedGroupConfig{
		Name:       "ovr",
		RulePreset: config.RulePresetMRS,
		RuleOverrides: &config.RuleOverrides{
			Providers: map[string]map[string]any{
				"google": {"interval": 7200},
			},
			Rules: []string{"DOMAIN-SUFFIX,example.com,DIRECT", "MATCH,DIRECT"},
		},
	}
}

// TestRuleOverridesProvidersMerge providers 按名浅合并：未被覆盖字段保留、被覆盖字段生效。
func TestRuleOverridesProvidersMerge(t *testing.T) {
	grp := overrideGrp()
	out, err := buildGroupMihomoYAML(grp, nil)
	if err != nil {
		t.Fatalf("渲染失败: %v", err)
	}
	s := string(out)
	if !strings.Contains(s, "7200") {
		t.Fatalf("Google 的 interval 应被覆盖为 7200:\n%.600s", s)
	}
	if !strings.Contains(s, "DOMAIN-SUFFIX,example.com,DIRECT") {
		t.Fatalf("rules 应被整段替换:\n%.600s", s)
	}
}

// TestRuleOverridesUnknownField 未知 provider 字段装配期报错，不静默塞进产物。
func TestRuleOverridesUnknownField(t *testing.T) {
	grp := overrideGrp()
	grp.RuleOverrides.Providers = map[string]map[string]any{
		"google": {"bogus-field": 1},
	}
	_, err := buildGroupMihomoYAML(grp, nil)
	if err == nil || !strings.Contains(err.Error(), "bogus-field") {
		t.Fatalf("未知字段应报错并指名，得到 err=%v", err)
	}
}
