package parser_test

import (
	"testing"

	"github.com/Wenaixi/submatrix/converter/parser"
)

// TestParsePairLineMergesWsOpts 覆盖 ws-path 与 ws-headers 同时出现时的合并。
// 旧实现两个 case 都整体赋值 ws-opts，后写的会覆盖先写的，两种顺序必有一种丢字段。
func TestParsePairLineMergesWsOpts(t *testing.T) {
	cases := []struct {
		name string
		in   string
	}{
		{
			name: "先 path 后 headers",
			in:   "n = vmess, 1.2.3.4, 443, uuid=u, ws-path=/a, ws-headers=Host:cdn.example.com|X-Real-IP:1.2.3.4",
		},
		{
			name: "先 headers 后 path",
			in:   "n = vmess, 1.2.3.4, 443, uuid=u, ws-headers=Host:cdn.example.com|X-Real-IP:1.2.3.4, ws-path=/a",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ps, err := parser.Parse(tc.in)
			if err != nil {
				t.Fatalf("解析失败: %v", err)
			}
			if len(ps) != 1 {
				t.Fatalf("节点数 = %d, want 1", len(ps))
			}
			opts, ok := ps[0].Get("ws-opts").(map[string]any)
			if !ok {
				t.Fatalf("ws-opts 缺失或类型错误: %v", ps[0].Get("ws-opts"))
			}
			if opts["path"] != "/a" {
				t.Fatalf("path = %v, want /a", opts["path"])
			}
			headers, ok := opts["headers"].(map[string]any)
			if !ok {
				t.Fatalf("headers 缺失或类型错误: %v", opts["headers"])
			}
			if headers["Host"] != "cdn.example.com" {
				t.Fatalf("Host = %v, want cdn.example.com", headers["Host"])
			}
			if headers["X-Real-IP"] != "1.2.3.4" {
				t.Fatalf("X-Real-IP = %v, want 1.2.3.4", headers["X-Real-IP"])
			}
		})
	}
}
