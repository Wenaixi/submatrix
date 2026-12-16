package save

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// TestTemplateBranchLoopbackLiteralOnly 回归 SAVE-10：
// 真正驱动 fetchMihomoTemplate：回环字面量走本地分支读文件，
// 公网 .invalid 域名不得被旧 IsLocalURL 的保守判定误入本地分支。
func TestTemplateBranchLoopbackLiteralOnly(t *testing.T) {
	if config.GlobalConfig == nil {
		config.GlobalConfig = &config.Config{}
	}
	orig := config.GlobalConfig
	t.Cleanup(func() { config.GlobalConfig = orig })
	cfg := *orig
	outDir := t.TempDir()
	content := []byte("mixed-port: 7890\n")
	if err := os.WriteFile(filepath.Join(outDir, "Mihomo-Rules-CDN.yaml"), content, 0o644); err != nil {
		t.Fatal(err)
	}
	cfg.OutputDir = outDir
	cfg.MihomoOverwriteURL = "http://127.0.0.1:8199/Mihomo-Rules-CDN.yaml"
	config.GlobalConfig = &cfg

	// 回环字面量：走本地分支，返回临时目录里的已知模板内容。
	for _, u := range []string{
		"http://127.0.0.1:8199/Mihomo-Rules-CDN.yaml",
		"http://localhost:8199/Mihomo-Rules-CDN.yaml",
		"http://[::1]:8199/Mihomo-Rules-CDN.yaml",
	} {
		cfg.MihomoOverwriteURL = u
		config.GlobalConfig = &cfg
		data, err := fetchMihomoTemplate()
		if err != nil {
			t.Fatalf("回环 URL %s 应走本地分支读本地文件，实际错误 %v", u, err)
		}
		if string(data) != string(content) {
			t.Fatalf("回环 URL %s 应返回本地文件内容，得到 %q", u, data)
		}
	}

	// 公网 .invalid：必须走远程路径，不得误入本地分支。
	// 旧 IsLocalURL 会保守返回 true → 误读本地文件（返回成功）或报"本地模板不可达"。
	cfg.MihomoOverwriteURL = "https://no-such-host.invalid/Mihomo-Rules-CDN.yaml"
	config.GlobalConfig = &cfg
	data, err := fetchMihomoTemplate()
	if err == nil && string(data) == string(content) {
		t.Fatal("公网 .invalid URL 不得被判为本地而读到本地文件内容")
	}
	if err != nil && strings.Contains(err.Error(), "本地模板不可达") {
		t.Fatalf("公网 URL 误入本地分支（旧 IsLocalURL），错误 %v", err)
	}
}
