package utils

import (
	"encoding/json"
	"math"
	"strings"
)

// ParsePort 是端口解析与合法性校验的唯一真源（1-65535）。
//
// converter/model 与 proxy/parse 共用这一份实现，避免两套解析各自截断：
//   - 数值类型必须可表示为 int；float 必须是整数值（443.5 这类小数拒绝，不再截断）；
//   - 字符串只接受纯数字（允许首尾空白），带符号的 "+443" / "-1" 拒绝；
//   - int64/uint64/uint32 等宽类型先做范围检查，32 位平台上不因窄化回绕成合法端口；
//   - 溢出与其它类型一律非法。
func ParsePort(v any) (int, bool) {
	port, ok := parsePortValue(v)
	if !ok || port < 1 || port > 65535 {
		return 0, false
	}
	return port, true
}

// ParseStrictInt 严格解析整数值，语义与 ParsePort 的数值部分一致（不含端口范围）：
// 整数与无符号整数按平台 int 收窄，浮点只接受有限整值（64.0 可以，64.5/NaN/Inf 不行），
// 字符串必须是纯十进制数字（" 64 " 可以去空白，"64.5"/"+64" 不行）。
// 供 mtu / alterId 等非端口数值字段复用同一口径，避免各写一套有损转换。
func ParseStrictInt(v any) (int, bool) {
	return parsePortValue(v)
}

// parsePortValue 解析端口数值（不含 1-65535 范围判断，但保证 int 可表示且无回绕）。
func parsePortValue(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int8:
		return int(n), true
	case int16:
		return int(n), true
	case int32:
		return int(n), true
	case int64:
		return narrowInt64(n)
	case uint:
		return narrowUint64(uint64(n))
	case uint8:
		return int(n), true
	case uint16:
		return int(n), true
	case uint32:
		return narrowUint64(uint64(n))
	case uint64:
		return narrowUint64(n)
	case float32:
		return parseFloatPort(float64(n))
	case float64:
		return parseFloatPort(n)
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return narrowInt64(i)
		}
		return 0, false
	case string:
		return parsePortDigits(n)
	default:
		return 0, false
	}
}

// narrowInt64 把 int64 收窄成 int，超出平台 int 范围即失败。
// 32 位平台上 int64(1<<32+443) 会回绕成 443，必须在此拦下。
func narrowInt64(n int64) (int, bool) {
	if n < math.MinInt || n > math.MaxInt {
		return 0, false
	}
	return int(n), true
}

// narrowUint64 把无符号宽类型收窄成 int，超过平台 MaxInt 即失败。
func narrowUint64(n uint64) (int, bool) {
	if n > math.MaxInt {
		return 0, false
	}
	return int(n), true
}

func parseFloatPort(f float64) (int, bool) {
	if math.IsNaN(f) || math.IsInf(f, 0) || f != math.Trunc(f) {
		return 0, false
	}
	// 端口上限 65535，超出 int32 的值直接判非法，避免浮点转 int 溢出。
	if f < math.MinInt32 || f > math.MaxInt32 {
		return 0, false
	}
	return int(f), true
}

func parsePortDigits(s string) (int, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, false
		}
		d := int(r - '0')
		if n > (math.MaxInt-d)/10 {
			return 0, false
		}
		n = n*10 + d
	}
	return n, true
}
