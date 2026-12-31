package config

import (
	"fmt"
	"strings"
	"testing"
)

// TestValidateGlobalEnums 锁定全局枚举校验的判据、顺序与文案：
// WebUI 保存与 subctl 共用此函数，错误文案和顺序必须保持不变。
func TestValidateGlobalEnums(t *testing.T) {
	t.Run("空配置与合法值无问题", func(t *testing.T) {
		if got := ValidateGlobalEnums(Config{}); len(got) != 0 {
			t.Fatalf("空配置应合法，实际问题 %v", got)
		}
		valid := Config{
			ISPMode:        " LOCAL ",
			ProgressMode:   "STAGE",
			S3BucketLookup: "DNS",
			Platforms:      []string{"OpenAI", " youtube "},
			NameBlocks:     []NameBlock{{Type: NameBlockCountry}, {Type: NameBlockCountryTag}},
		}
		if got := ValidateGlobalEnums(valid); len(got) != 0 {
			t.Fatalf("合法值不应报错，实际 %v", got)
		}
		empty := Config{
			ISPMode:        "",
			ProgressMode:   "",
			S3BucketLookup: "",
			Platforms:      []string{},
			NameBlocks:     []NameBlock{},
		}
		if got := ValidateGlobalEnums(empty); len(got) != 0 {
			t.Fatalf("显式空串与空切片应合法，实际 %v", got)
		}
	})

	t.Run("五类未知值按固定顺序与原有文案返回", func(t *testing.T) {
		bad := Config{
			ISPMode:        "bogus",
			ProgressMode:   "bogus",
			S3BucketLookup: "bogus",
			Platforms:      []string{"openai", "bogus"},
			NameBlocks:     []NameBlock{{Type: "bogus"}},
		}
		got := ValidateGlobalEnums(bad)
		want := []string{
			"全局 isp-mode 未知: bogus（合法值: auto, local, off）",
			"全局 progress-mode 未知: bogus（合法值: auto, stage）",
			"全局 s3-bucket-lookup 未知: bogus（合法值: dns, path, auto）",
			"全局 platforms 未知平台: bogus（合法值: x, openai, copilot, netflix, disney, youtube, gemini, tiktok, iprisk）",
			fmt.Sprintf("全局 name-blocks 未知类型: bogus（合法值: %s）", strings.Join(KnownNameBlockTypes(), ", ")),
		}
		if len(got) != len(want) {
			t.Fatalf("应返回 %d 个问题，实际 %d：%v", len(want), len(got), got)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("第 %d 个问题文案不符：\n实际 %s\n期望 %s", i+1, got[i], want[i])
			}
		}
	})

	t.Run("空元素与空类型各自非法", func(t *testing.T) {
		got := ValidateGlobalEnums(Config{
			Platforms:  []string{"openai", "  "},
			NameBlocks: []NameBlock{{Type: "country"}, {Type: ""}},
		})
		if len(got) != 2 || !strings.Contains(got[0], "platforms") || !strings.Contains(got[1], "name-blocks") {
			t.Fatalf("空平台元素与空块类型应各报一个问题，实际 %v", got)
		}
	})
}
