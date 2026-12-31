package producer

import (
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/converter/model"
)

// TestUppercaseNetworkKeepsWebSocketTransport 锁定 network 判据大小写不敏感：
// 安全闸放行 network=WS 时，写出侧不得丢掉 ws 传输写成裸 TCP。
// 先能红：把写出侧改回原始 networkOf 精确比较时，Surge/Loon/QX 都不再含
// ws 传输参数，sing-box 会把节点整体跳过。
func TestUppercaseNetworkKeepsWebSocketTransport(t *testing.T) {
	p := model.Normalize(map[string]any{
		"name": "n", "type": "vless", "server": "1.2.3.4", "port": 443, "uuid": "u-1",
		"tls": true, "network": "WS",
		"ws-opts": map[string]any{"path": "/w", "headers": map[string]any{"Host": "w.com"}},
	})

	if line, ok := surgeLine(p); !ok || !strings.Contains(line, "ws=true") || !strings.Contains(line, "ws-path=/w") {
		t.Fatalf("Surge 应保留 ws 传输，实际 ok=%v line=%q", ok, line)
	}
	if line, ok := loonLine(p); !ok || !strings.Contains(line, "transport=ws") {
		t.Fatalf("Loon 应保留 ws 传输，实际 ok=%v line=%q", ok, line)
	}
	if line, ok := qxLine(p); !ok || !strings.Contains(line, "obfs=wss") {
		t.Fatalf("QX 应保留 wss 传输，实际 ok=%v line=%q", ok, line)
	}
	ob, ok := toSingBoxOutbound(p)
	if !ok {
		t.Fatal("sing-box 不应跳过合法的 ws 节点（大写 network）")
	}
	tr, _ := ob["transport"].(map[string]any)
	if tr["type"] != "ws" {
		t.Fatalf("sing-box 应写出 ws transport，实际 transport=%v", ob["transport"])
	}
}