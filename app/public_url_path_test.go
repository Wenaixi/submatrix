package app

// save-converter-07 裁决：显式拒绝带路径的 public-url，不支持前缀。
// 纯函数口径见 config/public_base_test.go 的 TestValidatePublicBaseURL；
// 本文件证明保存入口（updateConfig）真的接上了这道闸。

import (
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

func TestUpdateConfigPublicURLPath(t *testing.T) {
	// loadConfig 是整结构覆盖，只还原指针不够，按值备份再写回。
	old := *config.GlobalConfig
	t.Cleanup(func() { *config.GlobalConfig = old })

	cases := []struct {
		name   string
		public string
		wantOK bool
	}{
		{"根地址允许", "https://sub.example.com", true},
		{"根地址尾斜杠允许", "https://sub.example.com/", true},
		{"带路径拒绝", "https://sub.example.com/submatrix", false},
		{"带路径尾斜杠拒绝", "https://sub.example.com/submatrix/", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app, path := updateConfigTestApp(t)
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}

			content := "api-key: 'test-admin-key'\npublic-url: '" + tc.public + "'\n"
			w := postConfig(t, app, content)

			if tc.wantOK {
				if w.Code != http.StatusOK {
					t.Fatalf("public-url=%q 应保存成功，实际 %d body=%s", tc.public, w.Code, w.Body.String())
				}
				return
			}
			if w.Code != http.StatusBadRequest {
				t.Fatalf("带路径的 public-url 必须 400，实际 %d body=%s", w.Code, w.Body.String())
			}
			if !strings.Contains(w.Body.String(), "路径前缀") {
				t.Fatalf("错误文案应点明不支持路径前缀，实际 %s", w.Body.String())
			}
			after, _ := os.ReadFile(path)
			if string(after) != string(before) {
				t.Fatal("被拒绝的 public-url 仍写入了磁盘")
			}
		})
	}
}
