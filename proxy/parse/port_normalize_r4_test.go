package parse

import "testing"

// R4-06：NormalizeNode 不对端口做有损改写。
// 443.5 / +443 必须原样保留并被严格闸拒绝，而不是先截成 443 再放行。
func TestNormalizeNodeNoLossyPortRewrite(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   any
	}{
		{"字符串小数", "443.5"},
		{"带正号", "+443"},
	} {
		m := map[string]any{"name": "n", "type": "http", "server": "1.1.1.1", "port": tc.in}
		if NormalizeNode(m) {
			t.Errorf("[%s] 非法端口节点应被严格闸拒绝", tc.name)
		}
		if m["port"] == 443 {
			t.Errorf("[%s] 端口不得被有损改写成 443，got=%v", tc.name, m["port"])
		}
		if _, tlsSet := m["tls"]; tlsSet {
			t.Errorf("[%s] 非 443 端口不得触发 http→https 推断", tc.name)
		}
	}

	// 合法端口仍归一为 int，下游 producer 依赖该形态。
	m := map[string]any{"name": "n", "type": "ss", "server": "1.1.1.1", "port": "8388"}
	if !NormalizeNode(m) {
		t.Fatal("合法端口应通过")
	}
	if m["port"] != 8388 {
		t.Fatalf("合法端口应归一为 int，got=%T %v", m["port"], m["port"])
	}
}
