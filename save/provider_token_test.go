package save

import (
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// useGlobalConfig 替换全局配置并在用例结束后恢复旧指针。
// 不恢复会污染同包后续测试：save_test.go 会把当时的值当作 original 再还原，
// 于是这里塞进去的 PublicURL/APIKey 会一直留到包结束。
func useGlobalConfig(t *testing.T, cfg *config.Config) {
	t.Helper()
	old := config.GlobalConfig
	t.Cleanup(func() { config.GlobalConfig = old })
	config.GlobalConfig = cfg
}

// TestBuildGroupMihomoYAMLNoTokenOnDisk 锁定新凭据链：落盘产物不含 token=，
// 占位符 {{ProviderURL}} 全部替换为本组裸直链（凭据只在网关下载期注入）。
func TestBuildGroupMihomoYAMLNoTokenOnDisk(t *testing.T) {
	useGlobalConfig(t, &config.Config{
		PublicURL:       "https://sub.example.com",
		SubscriptionKey: "secret-sub-key",
		APIKey:          "admin-key",
	})
	grp := config.ResolvedGroupConfig{Name: "mtf", RulePreset: config.RulePresetProFull}
	proxies := []map[string]any{{"name": "n1", "type": "http", "server": "1.1.1.1", "port": 80}}

	out, err := buildGroupMihomoYAML(grp, proxies)
	if err != nil {
		t.Fatalf("渲染失败: %v", err)
	}
	s := string(out)
	if strings.Contains(s, "token=") {
		t.Fatalf("落盘产物不得含 token=，凭据只在网关注入:\n%.400s", s)
	}
	if strings.Contains(s, "{{") {
		t.Fatalf("占位符不得残留:\n%.400s", s)
	}
	if !strings.Contains(s, "/group/mtf/all.yaml") {
		t.Fatalf("provider 直链应指向本组产物:\n%.400s", s)
	}
}

// TestGroupProviderURLNoToken 锁定 groupProviderURL 不再拼凭据。
func TestGroupProviderURLNoToken(t *testing.T) {
	useGlobalConfig(t, &config.Config{
		PublicURL:       "https://sub.example.com",
		SubscriptionKey: "secret-sub-key",
		APIKey:          "admin-key",
	})
	got := groupProviderURL(config.ResolvedGroupConfig{Name: "mtf"})
	if strings.Contains(got, "token=") || strings.Contains(got, "secret-sub-key") || strings.Contains(got, "admin-key") {
		t.Fatalf("直链不得含任何凭据: %s", got)
	}
	if got != "https://sub.example.com/group/mtf/all.yaml" {
		t.Fatalf("直链形态不对: %s", got)
	}
}
