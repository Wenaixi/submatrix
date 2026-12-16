package parse

import (
	"strings"
	"testing"
	"time"
)

// TestEnsureSchemeNoDNS 回归 PROXY-2：公网 .invalid 主机判定零 DNS，补 scheme 结果不变。
func TestEnsureSchemeNoDNS(t *testing.T) {
	start := time.Now()
	got := EnsureScheme("no-such-host.invalid/sub")
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("EnsureScheme 耗时过长（疑似仍走 DNS）: %v", elapsed)
	}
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
}
