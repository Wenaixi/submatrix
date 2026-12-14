package utils

import (
	"net"
	"testing"
)

// 这组测试固化 IsInternalIP 的判定边界。
// 它是全仓唯一的「内网/特殊段」口径入口，utils.IsLocalURL、
// check/dialguard.go 的 isDangerousIP、proxy/fetch.go 的 guardDialer
// 三处都依赖它——口径一旦退化，SSRF 防线会在三处同时失效。
func TestIsInternalIP(t *testing.T) {
	cases := []struct {
		ip     string
		want   bool
		reason string
	}{
		// RFC1918 三个私有段
		{"10.0.0.1", true, "10/8 私有"},
		{"172.16.5.4", true, "172.16/12 私有"},
		{"192.168.1.1", true, "192.168/16 私有"},
		// 回环
		{"127.0.0.1", true, "回环"},
		{"127.1.2.3", true, "127/8 任意"},
		{"::1", true, "IPv6 回环"},
		// 链路本地
		{"169.254.169.254", true, "云元数据地址（链路本地）"},
		{"fe80::1", true, "IPv6 链路本地"},
		// 未指定
		{"0.0.0.0", true, "未指定"},
		{"::", true, "IPv6 未指定"},
		// CGNAT 100.64.0.0/10 —— Go 的 IsPrivate 不含这一段，是本函数的重点
		{"100.64.0.1", true, "CGNAT 段起点"},
		{"100.64.255.255", true, "CGNAT /10 的第一个 /16 末位"},
		{"100.127.255.255", true, "CGNAT /10 终点"},
		{"100.63.255.255", false, "CGNAT 段之前，属公网"},
		{"100.128.0.0", false, "CGNAT 段之后，属公网"},
		{"0.1.2.3", true, "0.0.0.0/8 本地量程回归"},
		{"192.0.0.9", true, "192.0.0.0/24 IETF 特殊用途"},
		{"198.18.0.7", true, "198.18.0.0/15 基准保留"},
		{"240.1.2.3", true, "240.0.0.0/4 实验保留"},
		{"255.255.255.255", true, "有限广播"},
		// 正常公网地址必须放行
		{"8.8.8.8", false, "公网 DNS"},
		{"1.1.1.1", false, "公网 DNS"},
		{"2001:4860:4860::8888", false, "公网 IPv6"},
		// 解析失败按不可信处理
		{"", true, "空值/解析失败"},
	}

	for _, c := range cases {
		ip := net.ParseIP(c.ip)
		got := IsInternalIP(ip)
		if got != c.want {
			t.Errorf("IsInternalIP(%q) = %v，期望 %v（%s）", c.ip, got, c.want, c.reason)
		}
	}
}

// 回归：CGNAT 段必须被判为内网。
// 这条单独拎出来是因为 Go 的 net.IP.IsPrivate() 明确不覆盖该段，
// 一旦有人把实现改回「只用 IsPrivate」，本测试会立刻红。
func TestIsInternalIPCGNATRegression(t *testing.T) {
	ip := net.ParseIP("100.64.1.1")
	if ip == nil {
		t.Fatal("100.64.1.1 应能解析")
	}
	// 先确认标准库确实不认，这样本测试的意义才成立
	if ip.IsPrivate() {
		t.Skip("当前 Go 版本的 IsPrivate 已覆盖 CGNAT，本回归失去意义")
	}
	if !IsInternalIP(ip) {
		t.Fatal("100.64.1.1 属 CGNAT 段，IsInternalIP 必须判为内网")
	}
}
