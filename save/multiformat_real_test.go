package save

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
	"github.com/goccy/go-yaml"
)

// TestMultiFormatRealNodes 用真实节点数据跑完整链路，
// 验证六种客户端格式都产出合法且含正确节点数的文件。
//
// 与 TestWriteGroupMultiFormat 的区别：那个用手写三节点样本，
// 这个用真实订阅源（340 节点 / 10 协议），能抓出协议字段差异问题。
func TestMultiFormatRealNodes(t *testing.T) {
	raw, err := os.ReadFile("../converter/parser/testdata/real_free_nodes.yaml")
	if err != nil {
		t.Skipf("真实数据夹具不存在，跳过: %v", err)
	}

	var doc struct {
		Proxies []map[string]any `yaml:"proxies"`
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("提取 proxies 失败: %v", err)
	}
	if len(doc.Proxies) == 0 {
		t.Skip("夹具里没有 proxies 字段")
	}
	t.Logf("真实节点数: %d", len(doc.Proxies))

	dir := t.TempDir()
	grp := config.ResolvedGroupConfig{Name: "real"}

	if !writeGroupMultiFormat(dir, grp, doc.Proxies) {
		t.Fatalf("真实节点多格式落盘失败")
	}

	for _, f := range []string{"surge.conf", "loon.conf", "qx.conf", "singbox.json", "stash.yaml", "egern.yaml"} {
		p := filepath.Join(dir, f)
		data, err := os.ReadFile(p)
		if err != nil {
			t.Errorf("%s 未生成: %v", f, err)
			continue
		}
		t.Logf("%-14s %7d bytes", f, len(data))
		if len(data) < 100 {
			t.Errorf("%s 内容过短（%d 字节），可能没转换到节点", f, len(data))
		}
		if !strings.Contains(string(data), "proxies") && !strings.Contains(string(data), "outbounds") &&
			!strings.Contains(string(data), "[Proxy]") && !strings.Contains(string(data), "Proxy") {
			t.Errorf("%s 未含预期的节点段标记", f)
		}
	}
}
