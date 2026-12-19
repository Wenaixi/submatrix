package config

import "testing"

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
