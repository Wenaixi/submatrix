package save

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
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
		t.Fatalf("真实数据夹具缺失（应始终在仓）: %v", err)
	}

	var doc struct {
		Proxies []map[string]any `yaml:"proxies"`
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("提取 proxies 失败: %v", err)
	}
	if len(doc.Proxies) == 0 {
		t.Fatal("夹具里没有 proxies 字段（真实夹具损坏）")
	}
	t.Logf("真实节点数: %d", len(doc.Proxies))

	dir := t.TempDir()
	grp := config.ResolvedGroupConfig{Name: "real"}

	if !writeGroupMultiFormat(dir, grp, doc.Proxies) {
		t.Fatalf("真实节点多格式落盘失败")
	}

	// 行式格式按各自语法逐行校验，而不是找一个可能来自节点名的关键字。
	// 旧断言依赖夹具里某个节点名恰好含 "Proxy"，而那个节点正是必须跳过的
	// hysteria2 + salamander 混淆；节点被正确跳过之后断言就假失败了。
	lineCases := []struct {
		file string
		re   *regexp.Regexp
		min  int
	}{
		// Surge / Egern：名称 = 协议, 主机, 端口, 参数...（参数用 ", " 分隔）
		{"surge.conf", regexp.MustCompile(`^.+ = [A-Za-z0-9.+-]+, [^,]+, [0-9]+(, |$)`), 200},
		{"egern.yaml", regexp.MustCompile(`^.+ = [A-Za-z0-9.+-]+, [^,]+, [0-9]+(, |$)`), 200},
		// Loon 同源但参数不带空格：名称 = Shadowsocks,主机,端口,...
		{"loon.conf", regexp.MustCompile(`^.+ = [A-Za-z0-9.]+, ?[^,]+, ?[0-9]+(,|$)`), 200},
		// QX：协议=主机:端口, 参数..., tag=名称
		{"qx.conf", regexp.MustCompile(`^[a-z0-9]+=[^,]+:[0-9]+, .*tag=.+$`), 200},
	}
	for _, c := range lineCases {
		data, err := os.ReadFile(filepath.Join(dir, c.file))
		if err != nil {
			t.Errorf("%s 未生成: %v", c.file, err)
			continue
		}
		body := string(data)
		t.Logf("%-14s %7d bytes", c.file, len(data))

		ok := 0
		for _, line := range strings.Split(body, "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			if c.re.MatchString(line) {
				ok++
				continue
			}
			t.Errorf("%s 出现非法代理行: %q", c.file, line)
		}
		if ok < c.min {
			t.Errorf("%s 合法代理行只有 %d 条，少于 %d（产物可能整批丢失）", c.file, ok, c.min)
		}
		// 语义断言：hysteria2 的 salamander 混淆在行式格式里没有对应字段，
		// 必须整条跳过。它一旦出现，说明又退回「写成无混淆行」的旧行为。
		if strings.Contains(body, "Azarakhsh_Proxy") {
			t.Errorf("%s 出现了带 salamander 混淆的 hysteria2 节点（客户端按无混淆握手必失败）", c.file)
		}
	}

	// 结构化格式：解析顶层键并核对节点数量，而不是只找关键字。
	var sb struct {
		Outbounds []map[string]any `json:"outbounds"`
	}
	sbData, err := os.ReadFile(filepath.Join(dir, "singbox.json"))
	if err != nil {
		t.Errorf("singbox.json 未生成: %v", err)
	} else if err := json.Unmarshal(sbData, &sb); err != nil {
		t.Errorf("singbox.json 不是合法 JSON: %v", err)
	} else if len(sb.Outbounds) < 200 {
		t.Errorf("singbox.json outbounds 只有 %d 条，少于 200", len(sb.Outbounds))
	}

	var stash struct {
		Proxies []map[string]any `yaml:"proxies"`
	}
	stashData, err := os.ReadFile(filepath.Join(dir, "stash.yaml"))
	if err != nil {
		t.Errorf("stash.yaml 未生成: %v", err)
	} else if err := yaml.Unmarshal(stashData, &stash); err != nil {
		t.Errorf("stash.yaml 解析失败: %v", err)
	} else if len(stash.Proxies) < 200 {
		t.Errorf("stash.yaml proxies 只有 %d 条，少于 200", len(stash.Proxies))
	}
}
