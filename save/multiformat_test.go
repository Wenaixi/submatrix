package save

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// 一组最小可用的节点样本，覆盖三种常见协议。
var multiFormatProxies = []map[string]any{
	{"name": "ss-test", "type": "ss", "server": "1.2.3.4", "port": 8388, "cipher": "aes-256-gcm", "password": "p1"},
	{"name": "vmess-test", "type": "vmess", "server": "5.6.7.8", "port": 443, "uuid": "u1", "alterId": 0, "cipher": "auto", "tls": true},
	{"name": "trojan-test", "type": "trojan", "server": "9.9.9.9", "port": 8443, "password": "p2", "sni": "x.example.com"},
}

// TestWriteGroupMultiFormat 每个组在落盘 YAML 之外，还要产出各平台的配置格式，
// 这样客户端不用装 Sub-Store 也能拿到 Surge / Loon / QX / sing-box / Stash / Egern 订阅。
func TestWriteGroupMultiFormat(t *testing.T) {
	dir := t.TempDir()

	grp := config.ResolvedGroupConfig{Name: "free-a"}

	if !writeGroupMultiFormat(dir, grp, multiFormatProxies) {
		t.Fatalf("多格式落盘失败")
	}

	// 每个目标格式都必须真的产生非空文件
	wants := []struct{ file, mustContain string }{
		{"surge.conf", "ss-test"},
		{"loon.conf", "ss-test"},
		{"qx.conf", "ss-test"},
		{"singbox.json", "ss-test"},
		{"stash.yaml", "ss-test"},
		{"egern.yaml", "ss-test"},
	}
	for _, w := range wants {
		p := filepath.Join(dir, w.file)
		data, err := os.ReadFile(p)
		if err != nil {
			t.Errorf("%s 未生成: %v", w.file, err)
			continue
		}
		if len(data) == 0 {
			t.Errorf("%s 内容为空", w.file)
			continue
		}
		if !strings.Contains(string(data), w.mustContain) {
			t.Errorf("%s 应含节点名 %q，实际前 200 字节: %.200s", w.file, w.mustContain, string(data))
		}
	}
}

// TestWriteGroupMultiFormatEmpty 没有可用节点时不产出垃圾文件，
// 避免客户端拉到空配置后误判「订阅失效」。
func TestWriteGroupMultiFormatEmpty(t *testing.T) {
	dir := t.TempDir()
	grp := config.ResolvedGroupConfig{Name: "empty"}

	if writeGroupMultiFormat(dir, grp, nil) {
		t.Fatal("空节点列表不应报告成功")
	}
	if _, err := os.Stat(filepath.Join(dir, "surge.conf")); !os.IsNotExist(err) {
		t.Error("空节点列表不应生成 surge.conf")
	}
}
