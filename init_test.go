package main

import "testing"

// SUB_CHECK_PPROF 只认 Go 的布尔真值：此前用「非空即开」，false/0 也会在
// :61000 全网卡无鉴权启动 pprof。空值与假值必须关闭，非法值按关闭处理。
func TestPprofEnabled(t *testing.T) {
	cases := []struct {
		raw  string
		want bool
	}{
		{"", false},
		{"false", false},
		{"FALSE", false},
		{"0", false},
		{"f", false},
		{"no", false}, // ParseBool 不认 no：非法值按关闭
		{"garbage", false},
		{"1", true},
		{"true", true},
		{" TRUE ", true},
		{"t", true},
	}
	for _, tc := range cases {
		if got := pprofEnabled(tc.raw); got != tc.want {
			t.Errorf("pprofEnabled(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}
}
