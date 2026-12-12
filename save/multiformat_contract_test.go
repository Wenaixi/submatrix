package save

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// TestMultiFormatRemovesStaleWhenTargetHasNoNodes 是 save-converter-07 的回归。
//
// 症状：本轮 alive 非空，但某平台白名单全空（整组 tuic 对 Surge/Egern/Loon/QX）。
// 原实现 produce 成功但 data 为空时只 continue，既不写也不删：
// 上一轮的 surge.conf 继续分发早已淘汰的节点，而 all.yaml 已是新内容。
func TestMultiFormatRemovesStaleWhenTargetHasNoNodes(t *testing.T) {
	dir := t.TempDir()
	grp := config.ResolvedGroupConfig{Name: "proto-switch"}

	ssNode := map[string]any{
		"name": "ss-1", "type": "ss", "server": "1.2.3.4", "port": 8388,
		"cipher": "aes-256-gcm", "password": "p",
	}
	if !writeGroupMultiFormat(dir, grp, []map[string]any{ssNode}) {
		t.Fatal("第一轮多格式落盘失败")
	}
	surgePath := filepath.Join(dir, "surge.conf")
	if _, err := os.Stat(surgePath); err != nil {
		t.Fatalf("第一轮应产出 surge.conf: %v", err)
	}

	// 第二轮换成 tuic：四个行式平台白名单都没有它，sing-box / stash 支持。
	tuicNode := map[string]any{
		"name": "tuic-1", "type": "tuic", "server": "5.6.7.8", "port": 443,
		"uuid": "11111111-2222-3333-4444-555555555555", "password": "p",
	}
	writeGroupMultiFormat(dir, grp, []map[string]any{tuicNode})

	if _, err := os.Stat(surgePath); !os.IsNotExist(err) {
		t.Fatalf("本轮该平台无可用节点时旧 surge.conf 仍存在，客户端会继续连已淘汰节点")
	}
	// 有的平台仍应正常产出，不能被一并删掉
	if _, err := os.Stat(filepath.Join(dir, "singbox.json")); err != nil {
		t.Errorf("sing-box 支持 tuic，应照常产出: %v", err)
	}
}
