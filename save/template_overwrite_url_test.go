package save

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// withSaveConfig 复制当前全局配置做临时覆盖，测试结束恢复原值。
func withSaveConfig(t *testing.T, mutate func(*config.Config)) {
	t.Helper()
	if config.Current() == nil {
		config.Store(&config.Config{})
	}
	orig := config.Current()
	t.Cleanup(func() { config.Store(orig) })
	cfg := *orig
	mutate(&cfg)
	config.Store(&cfg)
}

// TestFetchTemplateByPresetConsultsConfiguredURL 回归 save-converter-6：
// 显式配置的 mihomo-overwrite-url 必须优先于内置 embed。
// 回环 URL 在 fetchMihomoTemplate 中走本地文件分支（SAVE-10 既有语义，
// 见 template_loopback_r4_test.go），因此用 output 下的同名文件代表
// 「显式配置指向的模板」；旧实现直接返回 embed，必红。
func TestFetchTemplateByPresetConsultsConfiguredURL(t *testing.T) {
	outDir := t.TempDir()
	unique := []byte("mixed-port: 7890\n# 显式配置的模板\n")
	if err := os.WriteFile(filepath.Join(outDir, "Mihomo-Rules-CDN.yaml"), unique, 0o644); err != nil {
		t.Fatal(err)
	}
	withSaveConfig(t, func(c *config.Config) {
		c.OutputDir = outDir
		c.MihomoOverwriteURL = "http://127.0.0.1:8199/Mihomo-Rules-CDN.yaml"
	})

	got, err := fetchTemplateByPreset(config.RulePresetProFull, "")
	if err != nil {
		t.Fatalf("不应报错：%v", err)
	}
	if !bytes.Equal(got, unique) {
		t.Fatalf("显式配置的 mihomo-overwrite-url 未被消费，返回 %d 字节（疑似内置 embed）", len(got))
	}
}

// TestFetchTemplateByPresetFallsBackToEmbed 断言显式 URL 未配置或拉取失败时
// 仍返回内置模板：坏 URL 不能让整份规则消失。
func TestFetchTemplateByPresetFallsBackToEmbed(t *testing.T) {
	embedded, ok := embeddedTemplate("Mihomo-Rules-126.yaml")
	if !ok {
		t.Fatal("内置 126 模板应存在")
	}
	cases := []struct {
		name string
		url  string
	}{
		{"未配置", ""},
		{"拉取失败", "http://127.0.0.1:8199/no-such-template.yaml"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withSaveConfig(t, func(c *config.Config) {
				c.OutputDir = t.TempDir()
				c.MihomoOverwriteURL = tc.url
			})
			got, err := fetchTemplateByPreset(config.RulePresetProFull, "")
			if err != nil {
				t.Fatalf("回退 embed 不应报错：%v", err)
			}
			if !bytes.Equal(got, embedded) {
				t.Fatalf("应回退内置模板，得到 %d 字节", len(got))
			}
		})
	}
}
