package utils

import "testing"

// R4-07：IPv6 zone（%ETH0）是接口名，Linux 下区分大小写，
// 去重指纹只小写地址部分，不得把 %ETH0 与 %eth0 合并。
func TestProxyKeyPreservesIPv6ZoneCase(t *testing.T) {
	node := func(server string) map[string]any {
		return map[string]any{"type": "ss", "server": server, "port": 443, "password": "p"}
	}
	if GenerateProxyKey(node("fe80::1%ETH0")) == GenerateProxyKey(node("fe80::1%eth0")) {
		t.Fatal("zone 大小写不同是不同接口，不得被去重合并")
	}
	if GenerateProxyKey(node("fe80::1%ETH0")) != GenerateProxyKey(node("FE80::1%ETH0")) {
		t.Fatal("地址部分应大小写不敏感，zone 原样保留")
	}
}
