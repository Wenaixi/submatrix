package utils

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// forbidDNS 注入恒失败的解析器并返回解析调用计数。
// 纯文本判定必须让计数保持 0：任何一次 DNS 尝试都会失败并被计数，
// 不像「耗时 < 2s」那样在解析器缓存命中时假绿。
func forbidDNS(t *testing.T) *atomic.Int32 {
	t.Helper()
	old := net.DefaultResolver
	var calls atomic.Int32
	net.DefaultResolver = &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			calls.Add(1)
			return nil, errors.New("测试注入：禁止 DNS")
		},
	}
	t.Cleanup(func() { net.DefaultResolver = old })
	return &calls
}

// TestLoopbackLiteralNoDNS 回归 PROXY-2：回环字面量零 DNS 判定，公网域名不因 DNS 失败误判本机。
func TestLoopbackLiteralNoDNS(t *testing.T) {
	calls := forbidDNS(t)
	for _, u := range []string{
		"http://127.0.0.1:8199/x",
		"http://localhost:8199/x",
		"http://[::1]:8199/x",
		"127.0.0.1:8199",
		"localhost:8199",
		"[::1]:8199",
	} {
		if !IsLoopbackLiteralURL(u) {
			t.Errorf("应判本机: %s", u)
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
	if n := calls.Load(); n != 0 {
		t.Fatalf("回环字面量判定不得触发 DNS，实际解析 %d 次", n)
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
