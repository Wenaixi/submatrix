package parse

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync/atomic"
	"testing"
)

// forbidDNS 注入恒失败的解析器并返回解析调用计数（与 utils 包回归同口径）。
// EnsureScheme 是纯文本判定，计数必须保持 0；用「耗时 < 2s」会在解析器缓存命中时假绿。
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

// TestEnsureSchemeNoDNS 回归 PROXY-2：公网 .invalid 主机判定零 DNS，补 scheme 结果不变。
func TestEnsureSchemeNoDNS(t *testing.T) {
	calls := forbidDNS(t)
	got := EnsureScheme("no-such-host.invalid/sub")
	if got != "http://no-such-host.invalid/sub" {
		t.Errorf("EnsureScheme 结果不符: %q", got)
	}
	// 回环字面量仍走 http。
	for _, raw := range []string{"127.0.0.1:8199/x", "localhost:8199/x", "[::1]:8199/x"} {
		got := EnsureScheme(raw)
		if !strings.HasPrefix(got, "http://") {
			t.Errorf("回环字面量应补 http://，输入 %q 实际 %q", raw, got)
		}
	}
	// NEW-1：[::1] 无 scheme 形态须经回环短路命中，而非兜底分支——
	// 兜底与短路同为 "http://"+s，外部不可区分；直接断言判定本身为真，
	// 若取主机段退回 strings.Split(s, ":")[0]（首段恒为 "["），此处必红。
	for _, raw := range []string{"[::1]:8199/x", "[::1]"} {
		if !loopbackHostLiteral(raw) {
			t.Errorf("回环字面量应被判定为回环（短路命中），输入 %q", raw)
		}
		if got := EnsureScheme(raw); got != "http://"+raw {
			t.Errorf("EnsureScheme 结果不符，输入 %q 实际 %q", raw, got)
		}
	}
	// 公网无 scheme 形态不得被判回环（防把短路改宽后误伤）。
	for _, raw := range []string{"example.com:8199/x", "no-such-host.invalid/sub"} {
		if loopbackHostLiteral(raw) {
			t.Errorf("公网地址不应判为回环，输入 %q", raw)
		}
	}
	if n := calls.Load(); n != 0 {
		t.Fatalf("EnsureScheme 不得触发 DNS，实际解析 %d 次", n)
	}
}
