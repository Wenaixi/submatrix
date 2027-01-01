package utils

import (
	"reflect"
	"testing"
)

// TestNormalizeNodeSkipReason 固化原因码只认四个精确小写字符串的边界。
func TestNormalizeNodeSkipReason(t *testing.T) {
	type customString string
	cases := []struct {
		name string
		raw  any
		want string
	}{
		{"协议过滤", "protocol_filter", "protocol_filter"},
		{"地区过滤", "region_filter", "region_filter"},
		{"端口非法", "port_invalid", "port_invalid"},
		{"未知", "unknown", "unknown"},
		{"空串", "", "unknown"},
		{"仅空白", " ", "unknown"},
		{"大写", "PROTOCOL_FILTER", "unknown"},
		{"首字母大写", "Protocol_Filter", "unknown"},
		{"前导空白", " protocol_filter", "unknown"},
		{"尾随空白", "region_filter ", "unknown"},
		{"尾随换行", "port_invalid\n", "unknown"},
		{"连字符变体", "protocol-filter", "unknown"},
		{"截断", "region", "unknown"},
		{"中文", "端口非法", "unknown"},
		{"nil", nil, "unknown"},
		{"整数", int(1), "unknown"},
		{"布尔", true, "unknown"},
		{"字符串切片", []string{"protocol_filter"}, "unknown"},
		{"字节切片", []byte("protocol_filter"), "unknown"},
		{"映射", map[string]any{"code": "protocol_filter"}, "unknown"},
		{"自定义字符串类型", customString("protocol_filter"), "unknown"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := NormalizeNodeSkipReason(tc.raw); got != tc.want {
				t.Fatalf("NormalizeNodeSkipReason(%T %v) = %q，期望 %q", tc.raw, tc.raw, got, tc.want)
			}
		})
	}
}

// TestNewSkipReasons 固化固定四键全零，且每次调用都返回互不共享的新 map。
func TestNewSkipReasons(t *testing.T) {
	want := map[string]int{
		"protocol_filter": 0,
		"region_filter":   0,
		"port_invalid":    0,
		"unknown":         0,
	}
	first := NewSkipReasons()
	if !reflect.DeepEqual(first, want) {
		t.Fatalf("NewSkipReasons() = %#v，期望固定四键全零 %#v", first, want)
	}
	first["protocol_filter"] = 7
	second := NewSkipReasons()
	if !reflect.DeepEqual(second, want) {
		t.Fatalf("修改上一次返回的 map 不应影响下一次调用，实际 %#v", second)
	}
}
