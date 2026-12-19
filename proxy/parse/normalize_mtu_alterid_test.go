package parse

import "testing"

// TestNormalizeNodeMTUAlterIDStrict 固化 mtu / alterId 的归一口径：
// 字符串纯整数与整值浮点转 int；小数、非数字串、负数一律省略，
// 绝不能带着 "64.5" / 64.5 这类值进产物（严格客户端会拒绝整份订阅）。
func TestNormalizeNodeMTUAlterIDStrict(t *testing.T) {
	base := func(extra map[string]any) map[string]any {
		m := map[string]any{"name": "n", "type": "vmess", "server": "1.2.3.4", "port": 443}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	cases := []struct {
		name      string
		key       string
		in        any
		want      any // nil 表示必须被省略
		wantExist bool
	}{
		{"mtu 字符串整数", "mtu", "1408", 1408, true},
		{"mtu 整值浮点", "mtu", 1408.0, 1408, true},
		{"mtu 小数浮点", "mtu", 1408.5, nil, false},
		{"mtu 小数字符串", "mtu", "1408.5", nil, false},
		{"mtu 非数字串", "mtu", "abc", nil, false},
		{"mtu 负数", "mtu", -1408, nil, false},
		{"mtu 零", "mtu", 0, nil, false},
		{"alterId 字符串整数", "alterId", "64", 64, true},
		{"alterId 零", "alterId", 0, 0, true},
		{"alterId 小数浮点", "alterId", 64.5, nil, false},
		{"alterId 小数字符串", "alterId", "64.5", nil, false},
		{"alterId 负数", "alterId", -1, nil, false},
		{"alter_id 字符串整数", "alter_id", "64", 64, true},
		{"alter_id 小数", "alter_id", 64.5, nil, false},
	}
	for _, tc := range cases {
		m := base(map[string]any{tc.key: tc.in})
		if !NormalizeNode(m) {
			t.Fatalf("%s: 节点应有效", tc.name)
		}
		got, exists := m[tc.key]
		if exists != tc.wantExist {
			t.Errorf("%s: %s 存在=%v，want %v（值 %v）", tc.name, tc.key, exists, tc.wantExist, got)
			continue
		}
		if !tc.wantExist {
			continue
		}
		n, ok := got.(int)
		if !ok || n != tc.want.(int) {
			t.Errorf("%s: %s=%T %v，want int %v", tc.name, tc.key, got, got, tc.want)
		}
	}
}

// TestToIntPortNoLossyTruncation 保证 URI 里的 mtu=1408.5 不再被截断成 1408：
// 严格解析失败返回 0，随后 NormalizeNode 省略该字段。
func TestToIntPortNoLossyTruncation(t *testing.T) {
	cases := []struct {
		in   any
		want int
	}{
		{"1408", 1408},
		{1408.0, 1408},
		{"1408.5", 0},
		{1408.5, 0},
		{"+1408", 0},
		{"abc", 0},
		{nil, 0},
	}
	for _, tc := range cases {
		if got := ToIntPort(tc.in); got != tc.want {
			t.Errorf("ToIntPort(%#v)=%d，want %d", tc.in, got, tc.want)
		}
	}
}
