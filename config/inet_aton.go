package config

import (
	"net/netip"
	"strconv"
	"strings"
)

// IsLoopbackHostLiteral 判断 host 是否为回环/未指定地址的字面量。
// 纯文本判定，不做 DNS 解析；集合与拨号前的前置检查一致：
// localhost / 127.0.0.0/8 / ::1 / 0.0.0.0 / ::，并兼容 inet_aton 点分写法
// （127.1、0177.0.0.1、0x7f.1、2130706433 等）。
//
// 这是全仓唯一实现：config.IsLoopbackLiteralURL 与 proxy 包的
// isLoopbackIPLiteral 都转调此处，避免出现「校验放行、运行期拒绝」的口径漂移。
func IsLoopbackHostLiteral(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if host == "localhost" {
		return true
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		addr = addr.Unmap()
		return addr.IsLoopback() || addr.IsUnspecified()
	}
	if addr, ok := parseInetAton(host); ok {
		return addr.IsLoopback() || addr.IsUnspecified()
	}
	return false
}

// parseInetAton 按 inet_aton 语义解析点分数字形态：
// 每段可为十进制、八进制（0 前缀）或十六进制（0x 前缀）；
// 段数 1~4，末段按剩余字节宽度展开（如 127.1 → 127.0.0.1）。
// 只接受纯数字段组成的字面量，域名直接返回 false。
func parseInetAton(host string) (netip.Addr, bool) {
	parts := strings.Split(host, ".")
	if len(parts) < 1 || len(parts) > 4 {
		return netip.Addr{}, false
	}
	vals := make([]uint64, len(parts))
	for i, p := range parts {
		if p == "" {
			return netip.Addr{}, false
		}
		base := 10
		s := p
		if len(s) > 2 && s[0] == '0' && (s[1] == 'x' || s[1] == 'X') {
			base, s = 16, s[2:]
		} else if len(s) > 1 && s[0] == '0' {
			base, s = 8, s[1:]
			if s == "" {
				s = "0"
			}
		}
		if s == "" {
			return netip.Addr{}, false
		}
		v, err := strconv.ParseUint(s, base, 32)
		if err != nil {
			return netip.Addr{}, false
		}
		vals[i] = v
	}
	// 非末段必须 ≤255；末段按 (5-n) 字节宽校验。
	n := len(vals)
	for i := 0; i < n-1; i++ {
		if vals[i] > 255 {
			return netip.Addr{}, false
		}
	}
	maxLast := uint64(1)<<(8*(5-n)) - 1
	if vals[n-1] > maxLast {
		return netip.Addr{}, false
	}
	var b [4]byte
	for i := 0; i < n-1; i++ {
		b[i] = byte(vals[i])
	}
	last := vals[n-1]
	for i := 3; i >= n-1; i-- {
		b[i] = byte(last)
		last >>= 8
	}
	return netip.AddrFrom4(b), true
}
