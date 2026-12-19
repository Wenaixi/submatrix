package save

import (
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// R6：显式回环 public-url 等同未配置：provider 直链回退本机自拉，
// 而不是把回环地址当公网直链写进产物。
func TestPublicBaseLoopbackFallsBackToLocal(t *testing.T) {
	old := config.GlobalConfig
	defer func() { config.GlobalConfig = old }()

	config.GlobalConfig = &config.Config{PublicURL: "http://127.0.0.1:8199", ListenPort: ":8899"}
	got := groupProviderURL(config.ResolvedGroupConfig{Name: "g"})
	want := "http://127.0.0.1:8899/group/g/all.yaml"
	if got != want {
		t.Fatalf("显式回环应按未配置处理, got %q want %q", got, want)
	}
}
