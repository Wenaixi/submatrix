package app

import (
	"net/http"
	"os"
	"strings"
	"testing"
)

func globalEnumConfig(extraTopLevel string) string {
	return "api-key: 'k'\nshare-password: 'pw-123456789'\n" + extraTopLevel +
		"groups:\n  - name: g1\n    enabled: true\n    urls:\n      - 'https://example.com/sub.yaml'\n"
}

// TestUpdateConfigRejectsUnknownGlobalEnums 锁定整份 YAML 保存入口的全局枚举闸：
// 五个全局枚举与 subctl validate 同口径，未知值必须 400 且不得写盘。
// 先能红：旧实现 updateConfig 不校验这些全局字段，均返回 200 并把坏值写入磁盘。
func TestUpdateConfigRejectsUnknownGlobalEnums(t *testing.T) {
	cases := []struct {
		name    string
		extra   string
		wantSub string
	}{
		{"全局 isp-mode", "isp-mode: bogus\n", "isp-mode"},
		{"全局 progress-mode", "progress-mode: bogus\n", "progress-mode"},
		{"全局 s3-bucket-lookup", "s3-bucket-lookup: bogus\n", "s3-bucket-lookup"},
		{"全局 platforms", "platforms:\n  - bogus\n", "platforms"},
		{"全局 name-blocks", "name-blocks:\n  - type: bogus\n", "name-blocks"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app, path := updateConfigTestApp(t)
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			w := postConfig(t, app, globalEnumConfig(tc.extra))
			if w.Code != http.StatusBadRequest {
				t.Fatalf("未知全局枚举应 400，实际 %d body=%s", w.Code, w.Body.String())
			}
			if !strings.Contains(w.Body.String(), tc.wantSub) || !strings.Contains(w.Body.String(), "bogus") {
				t.Fatalf("错误文案应点名 %s 与 bogus，实际 body=%s", tc.wantSub, w.Body.String())
			}
			after, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if string(after) != string(before) {
				t.Fatal("被拒绝的全局枚举配置仍写入了磁盘")
			}
		})
	}
}

// TestUpdateConfigAcceptsKnownGlobalEnums 锁定合法边界：
// 缺省（probe 默认值）、显式合法值（含大小写变体与兼容 countryTag 块）、
// 显式空串与空列表都必须保持 200，避免新增校验过严误伤既有配置。
func TestUpdateConfigAcceptsKnownGlobalEnums(t *testing.T) {
	cases := []struct {
		name  string
		extra string
	}{
		{"缺省五个全局枚举", ""},
		{
			"显式合法值与大小写变体",
			"isp-mode: LOCAL\nprogress-mode: STAGE\ns3-bucket-lookup: DNS\n" +
				"platforms:\n  - OpenAI\n  - youtube\n" +
				"name-blocks:\n  - type: country\n  - type: countryTag\n",
		},
		{
			"显式空串与空列表",
			"isp-mode: \"\"\nprogress-mode: \"\"\ns3-bucket-lookup: \"\"\nplatforms: []\nname-blocks: []\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app, _ := updateConfigTestApp(t)
			w := postConfig(t, app, globalEnumConfig(tc.extra))
			if w.Code != http.StatusOK {
				t.Fatalf("合法全局枚举应 200，实际 %d body=%s", w.Code, w.Body.String())
			}
		})
	}
}
