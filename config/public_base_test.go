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
