package main

import (
	"io"
	"os"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// captureStdout 接管 os.Stdout，返回 fn 执行期间打印的全部内容。
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("创建管道失败: %v", err)
	}
	os.Stdout = w
	defer func() { os.Stdout = old }()
	fn()
	if err := w.Close(); err != nil {
		t.Fatalf("关闭管道写端失败: %v", err)
	}
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("读取 stdout 失败: %v", err)
	}
	return string(out)
}

// F1：带下标的整段路径（groups.0.urls.0 / sub-urls.0）末段是数字，
// 会走整段分支；该分支必须带着路径的 URL 字段信息脱敏，
// 否则 signature 这类非凭据键的 query 会原样打印。
func TestGetWholeSectionIndexedURLRedacted(t *testing.T) {
	const sample = "https://example.com/sub?signature=SIGSECRET"
	p := writeTempConfig(t,
		"listen-port: ':8199'\n"+
			"api-key: 'k1234567890'\n"+
			"sub-urls: ['"+sample+"']\n"+
			"groups:\n"+
			"  - name: g1\n"+
			"    urls: ['"+sample+"']\n")
	captureExit(t)
	for _, path := range []string{"sub-urls.0", "groups.0.urls.0"} {
		path := path
		out := captureStdout(t, func() {
			if got := runCLI([]string{"subctl", "--config", p, "get", path}); got != 0 {
				t.Errorf("get %s 应成功，退出码 %d", path, got)
			}
		})
		if strings.Contains(out, "SIGSECRET") {
			t.Errorf("get %s 输出泄漏签名凭据: %q", path, out)
		}
		if !strings.Contains(out, "example.com") {
			t.Errorf("get %s 应输出脱敏后的 URL，得到 %q", path, out)
		}
	}
}

// F2：redactURLForPrint 既要清凭据片段，也要在解析失败时掩 userinfo。
func TestRedactURLForPrintFragmentAndUserinfo(t *testing.T) {
	for _, tc := range []struct{ in, secret string }{
		{"/bad#token=SECRET", "SECRET"},
		{"http://u:pass@h:abc/x", "pass"},
	} {
		if got := redactURLForPrint(tc.in); strings.Contains(got, tc.secret) {
			t.Errorf("redactURLForPrint(%q) 泄漏凭据: %q", tc.in, got)
		}
	}
	// 无凭据的片段是普通锚点，不得误清。
	if got := redactURLForPrint("https://example.com/x#section"); got != "https://example.com/x#section" {
		t.Errorf("普通片段不应被清，得到 %q", got)
	}
}

// F3：凭据等值比较必须 TrimSpace，与启动自愈 ensureSubscriptionKey 同口径。
func TestCredentialWarningsTrimEquality(t *testing.T) {
	warns := credentialWarnings(&config.Config{APIKey: "k123", SubscriptionKey: " k123 "})
	found := false
	for _, w := range warns {
		if strings.Contains(w, "等值") {
			found = true
		}
	}
	if !found {
		t.Errorf("两侧仅空白差异也应判等值，warnings=%v", warns)
	}
	for _, w := range credentialWarnings(&config.Config{APIKey: "k123", SubscriptionKey: "k456"}) {
		if strings.Contains(w, "等值") {
			t.Errorf("不同凭据不应报等值: %v", w)
		}
	}
}
