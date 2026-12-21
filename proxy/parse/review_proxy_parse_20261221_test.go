package parse

// 2026-12-21 审查修复的回归测试（proxy-parse-m5 / proxy-parse-m6）。
//
// m5：extractAndParseProxiesC 的整块 yaml.Unmarshal 没有体积上限，
// 单个 proxies: 块可达整份订阅大小，goccy 峰值约 100~150 倍，可撑爆 Go 堆。
// m6：mieru 节点只带合法 port-range 时被端口闸丢弃（port 与 port-range 二选一）。

import (
	"encoding/base64"
	"strings"
	"testing"
)

// m5：超过整块解析上限的 proxies 块不得整块 Unmarshal，应改走逐项 salvage：
// 超限的条目按失败计数丢弃，同块内的小条目照常救回。
func TestExtractAndParseProxiesOversizeBlockSalvagesSmallItems(t *testing.T) {
	// 每行 3MB（低于 4MB 行缓冲上限），三行块标量让单个条目超过 8MB 整块上限。
	huge := strings.Repeat("a", 3<<20)
	data := "proxies:\n" +
		"  - name: |\n" +
		"      " + huge + "\n" +
		"      " + huge + "\n" +
		"      " + huge + "\n" +
		"    type: http\n" +
		"    server: 1.2.3.4\n" +
		"    port: 8080\n" +
		"  - name: small\n" +
		"    type: http\n" +
		"    server: 5.6.7.8\n" +
		"    port: 8080\n"

	fc := NewFailCounter()
	got := extractAndParseProxiesC([]byte(data), fc)

	// 修复前：整块 Unmarshal 成功，两个节点都在，fc 为 0。
	if len(got) != 1 {
		t.Fatalf("超限块应只保留小条目，实际 %d 个节点", len(got))
	}
	if name, _ := got[0]["name"].(string); name != "small" {
		t.Fatalf("保留下来的应是小条目 small，实际 %q", got[0]["name"])
	}
	if fc.Load() == 0 {
		t.Fatal("超限条目应计入失败")
	}
}

// m6：mieru 链接只带 port-range 时不写 port（mihomo 拒绝两者并存），
// 但节点必须通过端口闸，不能被 NormalizeNode 丢弃。
func TestMieruPortRangeNodeSurvivesPortGate(t *testing.T) {
	raw := "me:secret@1.2.3.4:8964?port-range=8964-8965&profile=test"
	link := "mieru://" + base64.StdEncoding.EncodeToString([]byte(raw))

	nodes, err := ConvertsV2RayExtra([]byte(link))
	if err != nil || len(nodes) != 1 {
		t.Fatalf("mieru 链接应解出 1 个节点: err=%v n=%d", err, len(nodes))
	}
	if _, hasPort := nodes[0]["port"]; hasPort {
		t.Fatal("带 port-range 时不应同时写 port（mihomo 会拒绝该节点）")
	}
	if !NormalizeNode(nodes[0]) {
		t.Fatal("port-range 合法的 mieru 节点不应被端口闸丢弃")
	}
}

// m6 反向：不合法的 port-range 仍必须被拒绝，放宽闸门不等于放行一切。
func TestMieruInvalidPortRangeStillRejected(t *testing.T) {
	for _, rng := range []string{"9000-8000", "0-100", "100-70000", "8964", "a-b"} {
		raw := "me:secret@1.2.3.4:8964?port-range=" + rng + "&profile=test"
		link := "mieru://" + base64.StdEncoding.EncodeToString([]byte(raw))

		nodes, err := ConvertsV2RayExtra([]byte(link))
		if err != nil || len(nodes) != 1 {
			t.Fatalf("port-range=%q: mieru 链接应解出 1 个节点: err=%v n=%d", rng, err, len(nodes))
		}
		if NormalizeNode(nodes[0]) {
			t.Fatalf("非法 port-range %q 不应通过端口闸", rng)
		}
	}
}
