package config

import (
	"strings"
	"testing"
)

// R6：ExternalBaseURL 是 public-url 的唯一收敛口径：空或回环都视为未配置。
func TestPublicBaseExternalBaseURL(t *testing.T) {
	old := GlobalConfig
	defer func() { GlobalConfig = old }()

	cases := []struct {
		public string
		want   string
		ok     bool
	}{
		{"", "", false},
		{"   ", "", false},
		{"http://127.0.0.1:8199", "", false},
		{"http://localhost:8199", "", false},
		{"http://[::1]:8199", "", false},
		{"https://0.0.0.0", "", false},
		// 回环的 inet_aton 点分写法与尾点写法：必须与 127.0.0.1 同判，
		// 否则同一台机器会出现「换个写法就被当公网直链写进产物」。
		{"http://127.1:8199", "", false},
		{"http://0177.0.0.1:8199", "", false},
		{"http://0x7f.1:8199", "", false},
		{"http://2130706433:8199", "", false},
		{"http://127.0.0.1.:8199", "", false},
		{"http://localhost.:8199", "", false},
		// 会破坏 YAML/URL 拼接的字符：一律按未配置处理。
		{"http://exa mple.com", "", false},
		{`http://exa"mple.com`, "", false},
		// 空主机：Host 非空但 Hostname 为空，拼出的直链指不到任何主机。
		{"http://:8199", "", false},
		{"https://sub.example.com/", "https://sub.example.com", true},
	}
	for _, tc := range cases {
		GlobalConfig = &Config{PublicURL: tc.public}
		got, ok := ExternalBaseURL()
		if ok != tc.ok || got != tc.want {
			t.Errorf("PublicURL=%q: got (%q,%v), want (%q,%v)", tc.public, got, ok, tc.want, tc.ok)
		}
	}
}

// save-converter-07 裁决：public-url 只支持根路径，带 path 前缀显式拒绝。
//
// 理由：provider 直链、分享与导出链接都由基址拼 /group/... 生成，
// 反代若不剥前缀这些地址必然 401；剥不剥取决于部署形态，程序不猜。
// 空值是合法的「未配置」，因此 Validate 对空值返回 nil，而布尔口径的
// ValidPublicBaseURL 仍把空值视为不可用（供 ExternalBaseURL 使用）。
func TestValidatePublicBaseURL(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		wantErr bool
		wantMsg string
	}{
		{"空值表示未配置", "", false, ""},
		{"空白等同未配置", "   ", false, ""},
		{"根地址", "https://sub.example.com", false, ""},
		{"根地址尾斜杠", "https://sub.example.com/", false, ""},
		{"带端口", "https://sub.example.com:8443", false, ""},
		{"回环也是合法写法（是否可用另判）", "http://127.0.0.1:8199", false, ""},
		{"带路径", "https://sub.example.com/submatrix", true, "路径"},
		{"带路径尾斜杠", "https://sub.example.com/submatrix/", true, "路径"},
		{"带查询串", "https://sub.example.com?x=1", true, ""},
		{"非 http scheme", "ftp://sub.example.com", true, ""},
		{"空主机", "http://:8199", true, ""},
		{"带用户信息", "https://user:pass@sub.example.com", true, ""},
		{"含空白", "https://sub example.com", true, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidatePublicBaseURL(tc.raw)
			if (err != nil) != tc.wantErr {
				t.Fatalf("ValidatePublicBaseURL(%q) err=%v, wantErr=%v", tc.raw, err, tc.wantErr)
			}
			if tc.wantMsg != "" && (err == nil || !strings.Contains(err.Error(), tc.wantMsg)) {
				t.Fatalf("错误文案应包含 %q，实际 %v", tc.wantMsg, err)
			}
			// 布尔口径多一条「非空」要求：空值仍算不可用。
			wantBool := !tc.wantErr && strings.TrimSpace(tc.raw) != ""
			if got := ValidPublicBaseURL(tc.raw); got != wantBool {
				t.Errorf("ValidPublicBaseURL(%q)=%v, want %v", tc.raw, got, wantBool)
			}
		})
	}
}
