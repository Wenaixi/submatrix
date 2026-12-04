package save

// 本文件锁定 all.yaml 与 nodes-view.json 的命名一致性（CAND-26，2026-12-04）。
//
// 原先两次独立调用 RenameDuplicateNodes：rawList 是全集、proxiesList 是
// alive 子集，编号空间不同。skipped 排在 alive 之前时同一节点的名字会错位。

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/Wenaixi/submatrix/check"
	"github.com/Wenaixi/submatrix/config"
)

func TestRenamedNamesConsistentAcrossArtifacts(t *testing.T) {
	outDir := saveGroupTestEnv(t)
	grp := config.ResolvedGroupConfig{Name: "rename-consistency", RulePreset: config.RulePresetDirectPure}
	groupDir := filepath.Join(outDir, "groups", grp.Name)

	// 关键：skipped 排在 alive 之前，且三者同名。
	// 独立编号时会得到 rawList: skip1→"node", skip2→"node-1", alive→"node-2"
	// 而 proxiesList 单独编号: alive→"node" —— 错位就此产生。
	SaveGroup(grp, []check.Result{
		{Proxy: map[string]any{"name": "node", "type": "ss", "server": "1.1.1.1", "port": 80, "skipped": true}},
		{Proxy: map[string]any{"name": "node", "type": "ss", "server": "2.2.2.2", "port": 80, "skipped": true}},
		{Proxy: map[string]any{"name": "node", "type": "http", "server": "3.3.3.3", "port": 80}},
	}, nil)

	// all.yaml 里那个唯一节点叫什么
	allProxies := readProxies(t, filepath.Join(groupDir, "all.yaml"))
	if len(allProxies) != 1 {
		t.Fatalf("all.yaml 应有 1 个 alive 节点，实际 %d", len(allProxies))
	}
	allName, _ := allProxies[0].(map[string]any)["name"].(string)

	// nodes-view.json 里 server=3.3.3.3 的那个节点叫什么
	data, err := os.ReadFile(filepath.Join(groupDir, "nodes-view.json"))
	if err != nil {
		t.Fatalf("nodes-view.json 缺失: %v", err)
	}
	var view struct {
		Nodes []struct {
			Name   string `json:"name"`
			Server string `json:"server"`
		} `json:"nodes"`
	}
	if err := json.Unmarshal(data, &view); err != nil {
		t.Fatalf("解析 nodes-view.json 失败: %v", err)
	}
	var viewName string
	for _, n := range view.Nodes {
		if n.Server == "3.3.3.3" {
			viewName = n.Name
		}
	}

	if allName != viewName {
		t.Fatalf("同一节点在两处命名不一致: all.yaml=%q, nodes-view=%q", allName, viewName)
	}
}
