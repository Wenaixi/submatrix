package save

import (
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// TestGroupProviderURLUsesActualListenPort 验证 provider 直链的本机兜底端口
// 跟随 listen-port，而不是写死 8199；配置了 public-url 时优先使用 public-url。
func TestGroupProviderURLUsesActualListenPort(t *testing.T) {
	old := config.GlobalConfig
	defer func() { config.GlobalConfig = old }()

	for _, tc := range []struct{ port, want string }{
		{":8199", "http://127.0.0.1:8199/group/g/all.yaml"},
		{":8899", "http://127.0.0.1:8899/group/g/all.yaml"},
		{"0.0.0.0:9000", "http://127.0.0.1:9000/group/g/all.yaml"},
	} {
		config.GlobalConfig = &config.Config{ListenPort: tc.port}
		got := groupProviderURL(config.ResolvedGroupConfig{Name: "g"})
		if got != tc.want {
			t.Errorf("listen-port=%q: got %q, want %q", tc.port, got, tc.want)
		}
	}

	// 配置 public-url 时优先使用它
	config.GlobalConfig = &config.Config{PublicURL: "https://sub-s.wenxi.dev", ListenPort: ":8899"}
	got := groupProviderURL(config.ResolvedGroupConfig{Name: "g"})
	if got != "https://sub-s.wenxi.dev/group/g/all.yaml" {
		t.Errorf("public-url 应优先, got %q", got)
	}
}

// TestDefaultMihomoTemplateUsesListenPort 验证默认模板兜底地址同样跟随 listen-port。
func TestDefaultMihomoTemplateUsesListenPort(t *testing.T) {
	old := config.GlobalConfig
	defer func() { config.GlobalConfig = old }()

	config.GlobalConfig = &config.Config{ListenPort: ":8899"}
	source := strings.TrimSpace(config.GlobalConfig.MihomoOverwriteURL)
	if source == "" {
		source = config.LocalBaseURL() + "/Mihomo-Rules-CDN.yaml"
	}
	if source != "http://127.0.0.1:8899/Mihomo-Rules-CDN.yaml" {
		t.Errorf("默认模板地址未跟随 listen-port: %q", source)
	}
}
