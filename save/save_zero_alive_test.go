package save

// 本文件锁定 SaveGroup 在「本轮零可用」时的产物语义（2026-12-04）。
//
// 背景：8e76f4f 把守卫判据从 len(results) 改成 countAlive(results)，
// 但漏删了同时存在的 `&& len(historyPool) == 0`。后果是守卫只在
// 「零可用 **且** 历史池为空」时生效，而只要组引用过自己的 history.yaml，
// 历史池就会长期非空（scoreAndRecycle 每轮续命），守卫永远不触发。
// 恰好是长期运行的组——最需要保护上一份可用订阅的那类——完全失去保护。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/check"
	"github.com/Wenaixi/submatrix/config"
	"github.com/goccy/go-yaml"
)

// saveGroupTestEnv 隔离输出目录，避免污染真实 output/。
func saveGroupTestEnv(t *testing.T) string {
	t.Helper()
	if config.Current() == nil {
		config.Store(&config.Config{})
	}
	original := config.Current().Clone()
	t.Cleanup(func() { config.Store(original) })
	outDir := t.TempDir()
	config.Mutate(func(c *config.Config) { c.OutputDir = outDir })
	config.Mutate(func(c *config.Config) { c.ConfigDir = t.TempDir() })
	config.Mutate(func(c *config.Config) { c.RenameNode = false })
	return outDir
}

func readProxies(t *testing.T, path string) []any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%s 缺失: %v", filepath.Base(path), err)
	}
	var doc map[string]any
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatalf("%s 解析失败: %v", filepath.Base(path), err)
	}
	proxies, _ := doc["proxies"].([]any)
	return proxies
}

// TestSaveGroupZeroAliveKeepsAllYamlEvenWithHistory 是 DO-01 的回归。
//
// 场景：第一轮写出 1 个可用节点；第二轮本轮零可用，但历史池非空。
// 期望：all.yaml 保留第一轮的节点，不能被空列表覆盖。
func TestSaveGroupZeroAliveKeepsAllYamlEvenWithHistory(t *testing.T) {
	outDir := saveGroupTestEnv(t)
	grp := config.ResolvedGroupConfig{Name: "zero-alive-history", RulePreset: config.RulePresetDirectPure}
	groupDir := filepath.Join(outDir, "groups", grp.Name)

	SaveGroup(grp, []check.Result{
		{Proxy: map[string]any{"name": "alive-1", "type": "http", "server": "1.1.1.1", "port": 80}},
	}, nil)

	if got := readProxies(t, filepath.Join(groupDir, "all.yaml")); len(got) != 1 {
		t.Fatalf("第一轮 all.yaml 应有 1 个节点，实际 %d", len(got))
	}

	// 历史池非空：只要组引用过自己的 history.yaml 就会长期是这个状态
	history := []map[string]any{
		{"name": "old-1", "type": "http", "server": "9.9.9.9", "port": 80, "history_score": 12},
	}
	SaveGroup(grp, []check.Result{}, history)

	if got := readProxies(t, filepath.Join(groupDir, "all.yaml")); len(got) != 1 {
		t.Fatalf("本轮零可用时 all.yaml 被覆盖（%d 个节点），上一份可用订阅已丢失", len(got))
	}

	// 历史池本身仍应照常落盘——守卫只保护主产物
	if _, err := os.Stat(filepath.Join(groupDir, "history.yaml")); err != nil {
		t.Fatalf("history.yaml 应照常写入: %v", err)
	}
}

// TestSaveGroupZeroAliveWritesEmptyWhenNoExistingFile 守住守卫的另一半：
// 磁盘上压根没有 all.yaml 时必须写出空列表，否则 /group/<name>/all.yaml 永远 404，
// 客户端连「这个组存在但没有可用节点」都看不到。
func TestSaveGroupZeroAliveWritesEmptyWhenNoExistingFile(t *testing.T) {
	outDir := saveGroupTestEnv(t)
	grp := config.ResolvedGroupConfig{Name: "zero-alive-fresh", RulePreset: config.RulePresetDirectPure}
	groupDir := filepath.Join(outDir, "groups", grp.Name)

	history := []map[string]any{
		{"name": "old-1", "type": "http", "server": "9.9.9.9", "port": 80, "history_score": 12},
	}
	SaveGroup(grp, []check.Result{}, history)

	got := readProxies(t, filepath.Join(groupDir, "all.yaml"))
	if len(got) != 0 {
		t.Fatalf("新组零可用应写出空列表，实际 %d 个节点", len(got))
	}
}

// TestSaveGroupZeroAliveWritesEmptyRawAndNodeView 固化 DO-04。
//
// all-raw.yaml 与 nodes-view.json 代表「本轮原始池的真实状态」，
// 与 all.yaml 的「保护上一份可用订阅」语义不同。原实现空结果时整段跳过，
// 于是磁盘上留着上一轮的节点：前端明细页继续显示早已不存在的节点。
func TestSaveGroupZeroAliveWritesEmptyRawAndNodeView(t *testing.T) {
	outDir := saveGroupTestEnv(t)
	grp := config.ResolvedGroupConfig{Name: "zero-alive-raw", RulePreset: config.RulePresetDirectPure}
	groupDir := filepath.Join(outDir, "groups", grp.Name)

	// 第一轮：2 个节点（1 alive + 1 skipped），all-raw 有 2 条
	SaveGroup(grp, []check.Result{
		{Proxy: map[string]any{"name": "alive-1", "type": "http", "server": "1.1.1.1", "port": 80}},
		{Proxy: map[string]any{"name": "skip-1", "type": "ss", "server": "2.2.2.2", "port": 80, "skipped": true}},
	}, nil)

	if got := readProxies(t, filepath.Join(groupDir, "all-raw.yaml")); len(got) != 2 {
		t.Fatalf("第一轮 all-raw.yaml 应有 2 个节点，实际 %d", len(got))
	}

	// 第二轮：零结果，all-raw 必须清空为 0，不能保留上一轮的 2 条
	SaveGroup(grp, []check.Result{}, nil)

	if got := readProxies(t, filepath.Join(groupDir, "all-raw.yaml")); len(got) != 0 {
		t.Fatalf("本轮空结果时 all-raw.yaml 仍保留 %d 个陈旧节点，应清空", len(got))
	}

	// nodes-view.json 同步清空
	data, err := os.ReadFile(filepath.Join(groupDir, "nodes-view.json"))
	if err != nil {
		t.Fatalf("nodes-view.json 缺失: %v", err)
	}
	if strings.Contains(string(data), "alive-1") || strings.Contains(string(data), "skip-1") {
		t.Errorf("nodes-view.json 仍保留上一轮节点: %s", data)
	}
}
