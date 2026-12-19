package proxies

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// 这组测试守护「前端命名预览与后端 Rename 产物格式一致」这一契约。
//
// 前端实现见 frontend/src/views/groups/namingPreviewCore.js，
// 断言脚本 frontend/scripts/check-naming-preview.mjs 直接执行它。
// 期望值不再各自硬编码：两边同读 testdata/naming_contract.json，
// 任何一方改了格式都会与同一份 fixture 对照而露馅。
//
// 【输入契约：country 必须是两字母代码，不是中文国家名】
// res.Country 来自位置查询 API（"HK"/"JP"/"SG"），真实产物形如 🇮🇹IT²_1。
// 注意 CountryCodeToFlag 用 Go 的 len 判长度，中文名的 len 是字节数，
// 所以传中文必然得到海盗旗——这不是 bug，是「输入本就该是代码」的体现。
type renameContractCase struct {
	Desc     string `json:"desc"`
	Country  string `json:"country"`
	Tag      string `json:"tag"`
	Enhanced bool   `json:"enhanced"`
	Want     string `json:"want"`
}

func TestRenameMatchesFrontendPreviewContract(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "naming_contract.json"))
	if err != nil {
		t.Fatalf("读取共享契约 fixture 失败: %v", err)
	}
	var cases []renameContractCase
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatalf("解析共享契约 fixture 失败: %v", err)
	}
	if len(cases) == 0 {
		t.Fatal("共享契约 fixture 为空")
	}
	for _, c := range cases {
		ResetRenameCounter()
		got := Rename(c.Country, c.Tag, c.Enhanced)
		if got != c.Want {
			t.Errorf("%s: Rename(%q,%q,%v) = %q，契约期望 %q",
				c.Desc, c.Country, c.Tag, c.Enhanced, got, c.Want)
		}
	}
}
