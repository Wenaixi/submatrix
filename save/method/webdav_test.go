package method

// WebDAV 上传器未接线，但 UploadToWebDAV 是它唯一的入口：
// URL 解析失败时构造函数返回 nil，入口必须返回错误而不是解引用 nil。

import (
	"context"
	"errors"
	"net"
	"sync/atomic"
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

func TestUploadToWebDAVInvalidURLDoesNotPanic(t *testing.T) {
	old := config.GlobalConfig
	defer func() { config.GlobalConfig = old }()
	// 端口非数字会让 url.Parse 失败，构造函数据此返回 nil。
	config.GlobalConfig = &config.Config{
		WebDAVURL:      "http://[::1]:bad",
		WebDAVUsername: "u",
		WebDAVPassword: "p",
	}
	if err := UploadToWebDAV([]byte("a: b\n"), "x.yaml"); err == nil {
		t.Fatal("非法 webdav URL 应返回错误")
	}
}

// forbidDNS 注入恒失败的解析器并返回解析调用计数。
// 纯文本回环判定必须让计数保持 0；一旦消费点换回 IsLocalURL，
// 解析失败会让它保守返回 true、代理被错误跳过，用例即红。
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

// config-utils-08 回归：DNS 不可用时，公网 WebDAV 必须仍然走代理。
// 旧实现用 utils.IsLocalURL 判定本地地址，它在 DNS 失败时保守返回 true，
// 于是离线环境下公网 WebDAV 被强制直连，配置的代理形同虚设。
func TestWebDAVPublicURLKeepsProxyOnDNSFailure(t *testing.T) {
	calls := forbidDNS(t)
	got := webdavProxy("https://webdav.example.com/dav",
		func() bool { return true },
		func() string { return "http://127.0.0.1:7890" })
	if got == nil {
		t.Fatal("DNS 失败时公网 WebDAV 仍应走代理，实际被判定为本地地址而直连")
	}
	if got.String() != "http://127.0.0.1:7890" {
		t.Fatalf("代理地址 = %s, want http://127.0.0.1:7890", got)
	}
	if n := calls.Load(); n != 0 {
		t.Fatalf("纯文本判定不得触发 DNS，实际解析 %d 次", n)
	}
}

// 回环字面量（含未指定地址）必须直连，且不得触发系统代理探测（保持原有惰性）。
func TestWebDAVLoopbackSkipsProxy(t *testing.T) {
	detected := false
	for _, u := range []string{
		"http://127.0.0.1:8080/dav",
		"http://localhost:8080/dav",
		"http://[::1]:8080/dav",
		"http://0.0.0.0:8080/dav",
	} {
		got := webdavProxy(u,
			func() bool { detected = true; return true },
			func() string { return "http://127.0.0.1:7890" })
		if got != nil {
			t.Errorf("回环地址应直连: %s，实际代理 %s", u, got)
		}
	}
	if detected {
		t.Error("回环地址不应触发系统代理探测")
	}
}

// 没有可用系统代理时直连；代理地址为空串时也不能构造空代理（必然拨号失败）。
func TestWebDAVNoProxyConfigured(t *testing.T) {
	if got := webdavProxy("https://webdav.example.com/dav",
		func() bool { return false },
		func() string { return "http://127.0.0.1:7890" }); got != nil {
		t.Errorf("未检测到系统代理时应直连，实际 %s", got)
	}
	if got := webdavProxy("https://webdav.example.com/dav",
		func() bool { return true },
		func() string { return "" }); got != nil {
		t.Errorf("代理地址为空时应直连，实际 %s", got)
	}
}
