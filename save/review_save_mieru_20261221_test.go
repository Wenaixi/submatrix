package save

import "testing"

// 回归（save-mieru，2026-12-21）：mieru 节点的端口是 port 与 port-range 二选一
// （mihomo adapter/outbound/mieru.go 明确拒绝两者并存）。proxy/parse 层已保留
// 只带合法 port-range 的节点，主产物端口闸不能把这类 alive 节点再标成 skipped。
// 判据必须与 proxy/parse/normalize.go 的 validMieruPortRange 对齐：
// 格式 "begin-end"，两端均为 1-65535 的纯数字端口，且 begin <= end；非字符串非法。
func TestValidProxyPortMieruPortRange(t *testing.T) {
	cases := []struct {
		name string
		p    map[string]any
		want bool
	}{
		{"合法范围", map[string]any{"type": "mieru", "port-range": "8964-8965"}, true},
		{"单端口范围", map[string]any{"type": "mieru", "port-range": "443-443"}, true},
		{"全端口范围", map[string]any{"type": "mieru", "port-range": "1-65535"}, true},
		{"两端空白", map[string]any{"type": "mieru", "port-range": " 8964 - 8965 "}, true},
		{"起始大于结束", map[string]any{"type": "mieru", "port-range": "8965-8964"}, false},
		{"起始为 0", map[string]any{"type": "mieru", "port-range": "0-8965"}, false},
		{"结束越界", map[string]any{"type": "mieru", "port-range": "8964-65536"}, false},
		{"非数字", map[string]any{"type": "mieru", "port-range": "abc-def"}, false},
		{"缺少结束", map[string]any{"type": "mieru", "port-range": "8964-"}, false},
		{"无连字符", map[string]any{"type": "mieru", "port-range": "8964"}, false},
		{"数值类型", map[string]any{"type": "mieru", "port-range": 8964}, false},
		{"非 mieru 不豁免", map[string]any{"type": "ss", "port-range": "8964-8965"}, false},
		{"mieru 带合法 port", map[string]any{"type": "mieru", "port": 8964}, true},
		{"mieru 非法 port 但范围合法", map[string]any{"type": "mieru", "port": "x", "port-range": "8964-8965"}, true},
		{"mieru 非法 port 且范围非法", map[string]any{"type": "mieru", "port": "x", "port-range": "8965-8964"}, false},
	}
	for _, tc := range cases {
		if got := validProxyPort(tc.p); got != tc.want {
			t.Errorf("%s: validProxyPort(%#v)=%v，want %v", tc.name, tc.p, got, tc.want)
		}
	}
}
