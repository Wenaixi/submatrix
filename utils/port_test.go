package utils

import (
	"encoding/json"
	"math"
	"strconv"
	"testing"
)

// R4-06：端口解析唯一真源。字符串必须纯数字，浮点必须整值，
// 宽类型不得在 32 位平台上窄化回绕成合法端口。
func TestParsePort(t *testing.T) {
	cases := []struct {
		name string
		v    any
		want int
		ok   bool
	}{
		{"int", 443, 443, true},
		{"int64", int64(8388), 8388, true},
		{"uint64", uint64(8388), 8388, true},
		{"纯数字字符串", "443", 443, true},
		{"带空白", " 443 ", 443, true},
		{"带正号", "+443", 0, false},
		{"负数", "-1", 0, false},
		{"字符串小数", "443.5", 0, false},
		{"字符串指数", "4e2", 0, false},
		{"零", 0, 0, false},
		{"上界", 65535, 65535, true},
		{"越界", 65536, 0, false},
		{"负浮点", -443.0, 0, false},
		{"浮点整值", 443.0, 443, true},
		{"浮点小数", 443.5, 0, false},
		{"NaN", math.NaN(), 0, false},
		{"Inf", math.Inf(1), 0, false},
		{"json 合法", json.Number("443"), 443, true},
		{"json 小数", json.Number("443.5"), 0, false},
		// 32 位平台上直接转 int 会回绕成 443，必须拦下。
		{"int64 回绕", int64(1)<<32 + 443, 0, false},
		{"uint64 回绕", uint64(1)<<32 + 443, 0, false},
		{"int64 上界", int64(math.MaxInt64), 0, false},
		{"uint64 上界", uint64(math.MaxUint64), 0, false},
		{"nil", nil, 0, false},
		{"bool", true, 0, false},
	}
	for _, tc := range cases {
		got, ok := ParsePort(tc.v)
		if ok != tc.ok || got != tc.want {
			t.Errorf("[%s] ParsePort(%v) = (%d,%v)，期望 (%d,%v)", tc.name, tc.v, got, ok, tc.want, tc.ok)
		}
	}
	if strconv.IntSize == 32 {
		if _, ok := ParsePort(int64(math.MaxInt32) + 1); ok {
			t.Error("32 位平台上超过 MaxInt32 的 int64 应被拒")
		}
	}
}
