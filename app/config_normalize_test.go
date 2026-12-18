package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// R3-2 回归：手写 YAML/WebUI 的大写枚举在 loadConfig 解码后统一归一，
// 保证 progress-mode: STAGE 走 stage、s3-bucket-lookup: DNS 走 dns。
func TestLoadConfigNormalizesEnumCase(t *testing.T) {
	restoreGlobalConfig(t)
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	body := "listen-port: ':8199'\n" +
		"api-key: 'k1234567890'\n" +
		"progress-mode: STAGE\n" +
		"s3-bucket-lookup: DNS\n" +
		"groups:\n" +
		"  - name: g1\n" +
		"    urls: ['https://example.com/a.yaml']\n"
	if err := os.WriteFile(cfgPath, []byte(body), 0o600); err != nil {
		t.Fatalf("写入临时配置失败: %v", err)
	}
	app := &App{configPath: cfgPath}
	if err := app.loadConfig(); err != nil {
		t.Fatalf("loadConfig 失败: %v", err)
	}
	if got := config.GlobalConfig.ProgressMode; got != "stage" {
		t.Errorf("progress-mode: STAGE 应归一为 stage，实际 %q", got)
	}
	if got := config.GlobalConfig.S3BucketLookup; got != "dns" {
		t.Errorf("s3-bucket-lookup: DNS 应归一为 dns，实际 %q", got)
	}

	// CloneResolved 已归一的 Platforms/ISPMode 保持既有口径。
	res := config.ResolveGroup(config.GroupConfig{Name: "g1", ISPMode: strPtrForNormalize("OFF")}, config.Config{Platforms: []string{"OpenAI"}})
	if res.ISPMode != "off" {
		t.Errorf("CloneResolved 应归一 ISPMode 为 off，实际 %q", res.ISPMode)
	}
	if len(res.Platforms) != 1 || res.Platforms[0] != "openai" {
		t.Errorf("CloneResolved 应归一 Platforms 为 openai，实际 %v", res.Platforms)
	}
}

func strPtrForNormalize(s string) *string { return &s }
