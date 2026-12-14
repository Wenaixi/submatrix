package app

import "testing"

// TestIsValidSubURLRelativeTightened 锁定保存口径与执行口径一致：
// 只有 /group/<组名>/<产物> 形态是合法系统内引用，其余 / 开头保存即拒。
func TestIsValidSubURLRelativeTightened(t *testing.T) {
	cases := []struct {
		url  string
		want bool
	}{
		{"/group/free-a/all.yaml", true},
		{"/group/free-a/all-raw.yaml", true},
		{"/group/mtf/mihomo.yaml", true},
		{"/sub/someone", false},
		{"/anything/else", false},
		{"/group", false},
		{"/group/mtf/history.yaml", false},
		{"/group/bad name/all.yaml", false},
		{"https://example.com/sub.yaml", true},
		{"http://example.com/sub.yaml", true},
		{"file:///etc/passwd", false},
		{"ss://example.com:8388#x", false},
	}
	for _, c := range cases {
		if got := isValidSubURL(c.url); got != c.want {
			t.Errorf("isValidSubURL(%q) = %v, want %v", c.url, got, c.want)
		}
	}
}

// TestValidateLocalContent 锁定本地内容上限：空合法，非空不得超过 8MB。
func TestValidateLocalContent(t *testing.T) {
	if msg := validateLocalContent(""); msg != "" {
		t.Errorf("空本地内容应合法，得到 %q", msg)
	}
	if msg := validateLocalContent("ss://x#y"); msg != "" {
		t.Errorf("短本地内容应合法，得到 %q", msg)
	}
	big := make([]byte, 8<<20+1)
	for i := range big {
		big[i] = 'a'
	}
	if msg := validateLocalContent(string(big)); msg == "" {
		t.Error("超 8MB 本地内容应被拒")
	}
}
