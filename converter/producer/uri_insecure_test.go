package producer

import (
	"net/url"
	"testing"

	"github.com/Wenaixi/submatrix/converter/model"
)

// TestURIProducerKeepsSkipCertVerify 锁定 URI 产物不得丢弃 skip-cert-verify。
// 解析端 converter/parser/uri.go 的 applyQueryParams 已能读回
// insecure / allowInsecure 并映射成 skip-cert-verify，
// 生产端若不写出对应参数，produce→parse 往返必然丢字段。
func TestURIProducerKeepsSkipCertVerify(t *testing.T) {
	cases := []struct {
		name  string
		typ   string
		extra map[string]any
		param string // 该协议在查询串里承载「跳过证书校验」的参数名
	}{
		{"vless", "vless", map[string]any{"uuid": "11111111-2222-3333-4444-555555555555", "tls": true}, "allowInsecure"},
		{"trojan", "trojan", map[string]any{"password": "pw"}, "allowInsecure"},
		{"hysteria2", "hysteria2", map[string]any{"password": "pw"}, "insecure"},
	}
	for _, tc := range cases {
		for _, scv := range []struct {
			label string
			value any
			want  bool
		}{
			{"true", true, true},
			{"false", false, false},
			{"缺省", nil, false},
		} {
			raw := map[string]any{
				"name": tc.name + "-" + scv.label, "type": tc.typ,
				"server": "1.2.3.4", "port": 443,
			}
			for k, v := range tc.extra {
				raw[k] = v
			}
			if scv.value != nil {
				raw["skip-cert-verify"] = scv.value
			}
			uri, err := nodeToURI(model.Normalize(raw))
			if err != nil {
				t.Fatalf("[%s/%s] nodeToURI 失败: %v", tc.name, scv.label, err)
			}
			u, err := url.Parse(uri)
			if err != nil {
				t.Fatalf("[%s/%s] URI 不合法: %v (%s)", tc.name, scv.label, err, uri)
			}
			got := u.Query().Get(tc.param)
			if scv.want {
				if got != "1" {
					t.Errorf("[%s/%s] 应输出 %s=1，得到 %q（%s）", tc.name, scv.label, tc.param, got, uri)
				}
			} else if got != "" {
				t.Errorf("[%s/%s] 不应输出 %s，得到 %q（%s）", tc.name, scv.label, tc.param, got, uri)
			}
		}
	}
}
