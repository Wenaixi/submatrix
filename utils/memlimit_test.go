package utils

import (
	"runtime"
	"testing"
)

// parseGoMemLimit 是 GOMEMLIMIT 语义的唯一解析入口：单位后缀顺序
// （TiB 必须先于 B 匹配）与 off/空值分支都在这里守护。
func TestParseGoMemLimit(t *testing.T) {
	cases := []struct {
		in      string
		want    int64
		wantErr bool
	}{
		{"1500MiB", 1500 << 20, false},
		{"1.5GiB", 3 << 29, false}, // 1.5 * 1GiB
		{"1TiB", 1 << 40, false},
		{"512KiB", 512 << 10, false},
		{"1024B", 1024, false},
		{"1048576", 1048576, false},
		{" 2GiB ", 2 << 30, false},
		{"0", 0, false},
		{"-1GiB", -1 << 30, false}, // 语法合法；调用方以 >0 过滤
		{"off", 0, true},
		{"OFF", 0, true},
		{"", 0, true},
		{"  ", 0, true},
		{"abc", 0, true},
		{"1XB", 0, true},
	}
	for _, tc := range cases {
		got, err := parseGoMemLimit(tc.in)
		if (err != nil) != tc.wantErr {
			t.Errorf("parseGoMemLimit(%q) err = %v, wantErr %v", tc.in, err, tc.wantErr)
			continue
		}
		if !tc.wantErr && got != tc.want {
			t.Errorf("parseGoMemLimit(%q) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

// ratio 越界（<=0 或 >1）回落到 0.75：与合法 0.75 的结果必须一致，
// 该比较与环境（Docker/cgroup/物理内存）无关。
func TestResolveMemoryLimitRatioClamp(t *testing.T) {
	base := ResolveMemoryLimit(0, 0.75)
	for _, ratio := range []float64{0, -1, 1.5, 2} {
		if got := ResolveMemoryLimit(0, ratio); got != base {
			t.Errorf("ratio %v 应回落到 0.75，got %d want %d", ratio, got, base)
		}
	}
}

// configMB > 0 时直接采用，不受 ratio 与环境影响。
func TestResolveMemoryLimitConfigMBPrecedence(t *testing.T) {
	if got, want := ResolveMemoryLimit(100, 0.1), int64(100)<<20; got != want {
		t.Errorf("configMB 应最高优先，got %d want %d", got, want)
	}
	if got, want := ResolveMemoryLimit(1, 99), int64(1)<<20; got != want {
		t.Errorf("configMB 应最高优先，got %d want %d", got, want)
	}
}

// 非 Linux 平台不存在 cgroup 文件，探测必须返回 0（调用方据此跳过上限设置）。
func TestDetectCgroupLimitNonLinux(t *testing.T) {
	if runtime.GOOS == "linux" {
		t.Skip("Linux 上 cgroup 文件可能真实存在")
	}
	if got := detectCgroupLimit(); got != 0 {
		t.Errorf("非 Linux 平台不应探测到 cgroup 限制，got %d", got)
	}
}

// GOMEMLIMIT=off 是 Go 官方的「关闭上限」语义：Resolve 必须返回 0，
// 不能被 cgroup / 物理内存兜底重新设上限（否则用户的显式关闭静默失效）。
// parseGoMemLimit 对 off 报错的行为由 TestParseGoMemLimit 单独固化。
func TestResolveMemoryLimitGoMemLimitOff(t *testing.T) {
	for _, raw := range []string{"off", "OFF", " off "} {
		t.Setenv("GOMEMLIMIT", raw)
		if got := ResolveMemoryLimit(0, 0.75); got != 0 {
			t.Errorf("GOMEMLIMIT=%q 应返回 0（关闭上限），got %d", raw, got)
		}
	}
}
