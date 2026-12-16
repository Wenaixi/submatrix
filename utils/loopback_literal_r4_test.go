package utils

import (
	"strings"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/config"
)

// TestLoopbackLiteralNoDNS 回归 PROXY-2：回环字面量零 DNS 判定，公网域名不因 DNS 失败误判本机。
func TestLoopbackLiteralNoDNS(t *testing.T) {
	for _, u := range []string{
		"http://127.0.0.1:8199/x",
		"http://localhost:8199/x",
		"http://[::1]:8199/x",
		"127.0.0.1:8199",
		"localhost:8199",
		"[::1]:8199",
	} {
		start := time.Now()
		if !IsLoopbackLiteralURL(u) {
			t.Errorf("应判本机: %s", u)
		}
		if elapsed := time.Since(start); elapsed > 2*time.Second {
			t.Errorf("回环判定应零 DNS 且快速，耗时 %v: %s", elapsed, u)
		}
	}
	// .invalid 永不解析：旧 IsLocalURL 会在此保守返回 true；纯文本判定必须为 false。
	for _, u := range []string{
		"https://no-such-host.invalid/sub",
		"https://sub-s.wenxi.dev/group/a/all.yaml",
	} {
		if IsLoopbackLiteralURL(u) {
			t.Errorf("公网地址不得判本机: %s", u)
		}
	}
	// EnsureScheme 的零 DNS 回归在 proxy/parse 包内（跨包 import 会成环）。
}

// TestWarpURLPublicGitHubStillWarped 回归 PROXY-2：WarpURL 对公网 GitHub 正常加前缀。
func TestWarpURLPublicGitHubStillWarped(t *testing.T) {
	old := config.GlobalConfig
	config.GlobalConfig = &config.Config{GithubProxy: "https://ghproxy/"}
	t.Cleanup(func() { config.GlobalConfig = old })

	raw := "https://raw.githubusercontent.com/foo/bar/main/clash.yaml"
	got := WarpURL(raw, true)
	if !strings.HasPrefix(got, "https://ghproxy/") {
		t.Errorf("公网 GitHub URL 应加 ghproxy 前缀，实际 %q", got)
	}
	// 回环地址直接返回，不走 ghproxy。
	loop := "http://127.0.0.1:8199/x"
	if got := WarpURL(loop, true); got != loop {
		t.Errorf("回环地址不应被 warp，实际 %q", got)
	}
}
