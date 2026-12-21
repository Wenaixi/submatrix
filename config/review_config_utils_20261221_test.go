package config

import "testing"

// 单元 config-utils 的回归测试（2026-12-21 评审）。
// config-utils-r5：public-url 的端口必须合法，否则坏地址会被写进客户端直链。
func TestReviewValidatePublicBaseURLRejectsBadPort(t *testing.T) {
	for _, raw := range []string{
		"https://sub.example.com:99999",
		"https://sub.example.com:0",
		"https://sub.example.com:",
	} {
		if err := ValidatePublicBaseURL(raw); err == nil {
			t.Errorf("ValidatePublicBaseURL(%q) 应报错，实际 nil", raw)
		}
	}
	for _, raw := range []string{
		"https://sub.example.com",
		"https://sub.example.com:8443",
		"http://127.0.0.1:8199",
	} {
		if err := ValidatePublicBaseURL(raw); err != nil {
			t.Errorf("ValidatePublicBaseURL(%q) 应放行，实际 %v", raw, err)
		}
	}

	// 坏端口不得成为对外基址。
	old := GlobalConfig
	defer func() { GlobalConfig = old }()
	GlobalConfig = &Config{PublicURL: "https://sub.example.com:99999"}
	if got, ok := ExternalBaseURL(); ok {
		t.Errorf("越界端口不得作为外部基址，实际 (%q,%v)", got, ok)
	}
}
