package proxies

// 本文件锁定策略选择的 DNS 独立性（CAND-24，2026-12-04）。
//
// 策略链原先用 utils.IsLocalURL，该函数 DNS 失败时保守返回 true，
// 于是 DNS 一抖动所有公网订阅都被判成本机，fetch-proxy 被静默跳过。
// isLoopbackLiteral 纯文本判定，不碰 DNS。

import "testing"

func TestIsLoopbackLiteral(t *testing.T) {
	loopback := []string{
		"http://127.0.0.1:8199/x",
		"http://localhost/x",
		"https://LOCALHOST/sub",
		"http://[::1]:8199/x",
		"http://0.0.0.0:8199/x",
		"localhost:8199/x", // 无 scheme
		// proxyconf-12：netip 判定补齐的回环形态
		"http://127.0.0.2:8199/x",
		"http://0x7f000001:8199/x",
		"http://2130706433:8199/x",
		"http://[::ffff:127.0.0.1]:8199/x",
		"http://[0:0:0:0:0:0:0:1]:8199/x",
	}
	for _, u := range loopback {
		if !isLoopbackLiteral(u) {
			t.Errorf("应判为本机: %s", u)
		}
	}

	notLoopback := []string{
		"https://example.com/sub",
		"https://sub.wenxi.dev/group/a/all.yaml",
		"http://192.168.1.10:8199/x", // 私网但非回环，可交给代理
		"http://10.0.0.5/x",
		"https://8.8.8.8/sub",
		"http://134744072:8199/x", // 8.8.8.8 的整数形态，非回环不得误判
		"http://[::ffff:8.8.8.8]:8199/x",
	}
	for _, u := range notLoopback {
		if isLoopbackLiteral(u) {
			t.Errorf("不该判为本机: %s", u)
		}
	}
}
