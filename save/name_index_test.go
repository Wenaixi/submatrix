package save

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/check"
	"github.com/Wenaixi/submatrix/config"
)

// 本文件固化「序号紧贴 index 块位置」这一修正。
//
// 旧实现把序号交给 RenameDuplicateNodes 追加在整串名字之后，
// mtf 组 + 后缀「免费A」产出 mtf|免费A-1；注释承诺的却是 mtf-1。
// 现在 check 层在 index 块位置留占位符，由 save 层填真实序号，
// 于是 mtf-1|免费A 才是正确产物。

// 占位符回填：首个节点保留裸名，后续从 1 起递增，且序号紧贴上一段
func TestResolveIndexPlaceholderKeepsPosition(t *testing.T) {
	nodes := []map[string]any{
		{"name": "mtf" + config.NameIndexPlaceholder + "|免费A"},
		{"name": "mtf" + config.NameIndexPlaceholder + "|免费A"},
		{"name": "mtf" + config.NameIndexPlaceholder + "|免费A"},
	}
	resolveIndexPlaceholders(nodes, "|")

	got := []string{
		nodes[0]["name"].(string),
		nodes[1]["name"].(string),
		nodes[2]["name"].(string),
	}
	want := []string{"mtf|免费A", "mtf-1|免费A", "mtf-2|免费A"}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("第 %d 个节点：期望 %q，实际 %q", i+1, want[i], got[i])
		}
	}
	if strings.HasSuffix(got[1], "-1") {
		t.Error("序号不应被追加到名字末尾——那是旧实现的错法")
	}
}

// 首节点裸名：占位符被删掉时两侧分隔符必须并成一个，不能留下 ||
func TestResolveIndexPlaceholderNoDoubleSeparator(t *testing.T) {
	nodes := []map[string]any{
		{"name": "mtf" + config.NameIndexPlaceholder + "|免费A"},
	}
	resolveIndexPlaceholders(nodes, "|")
	got := nodes[0]["name"].(string)
	if got != "mtf|免费A" {
		t.Errorf("裸名应得 mtf|免费A，实际 %q", got)
	}
	if strings.Contains(got, "||") {
		t.Errorf("不应留下连续分隔符，实际 %q", got)
	}
	if strings.Contains(got, config.NameIndexPlaceholder) {
		t.Errorf("占位符未被清理：%q", got)
	}
}

// 没有占位符的节点原样保留：这是迁移期「旧配置照常工作」的保证
func TestResolveIndexPlaceholderLeavesPlainNamesAlone(t *testing.T) {
	nodes := []map[string]any{{"name": "香港节点"}, {"name": "node-1"}}
	resolveIndexPlaceholders(nodes, "|")
	if got := nodes[0]["name"].(string); got != "香港节点" {
		t.Errorf("无占位符的名字不该被改动，实际 %q", got)
	}
	if got := nodes[1]["name"].(string); got != "node-1" {
		t.Errorf("无占位符的名字不该被改动，实际 %q", got)
	}
}

// 自定义分隔符同样要清理干净：序号仍然用短横线连接，与分隔符无关
func TestResolveIndexPlaceholderCustomSeparator(t *testing.T) {
	nodes := []map[string]any{
		{"name": "mtf" + config.NameIndexPlaceholder + "-免费A"},
		{"name": "mtf" + config.NameIndexPlaceholder + "-免费A"},
	}
	resolveIndexPlaceholders(nodes, "-")
	if got := nodes[0]["name"].(string); got != "mtf-免费A" {
		t.Errorf("自定义分隔符裸名应得 mtf-免费A，实际 %q", got)
	}
	if got := nodes[1]["name"].(string); got != "mtf-1-免费A" {
		t.Errorf("自定义分隔符应得 mtf-1-免费A，实际 %q", got)
	}
}

// 端到端：落盘后 all.yaml 与 nodes-view.json 里都不能残留占位符，
// 且名字形态是 mtf-1|免费A 而不是 mtf|免费A-1
func TestSaveGroupIndexBlockLandsAtItsPosition(t *testing.T) {
	outDir := saveGroupTestEnv(t)
	grp := config.ResolvedGroupConfig{
		Name:       "index-position",
		RulePreset: config.RulePresetDirectPure,
		Separator:  "|",
		// 只保留 groupName 与 custom，名字由测试直接给定占位符形态
		NameBlocks: []config.NameBlock{
			{Type: config.NameBlockGroupName},
			{Type: config.NameBlockIndex},
			{Type: config.NameBlockCustom, Text: "免费A"},
		},
	}
	groupDir := filepath.Join(outDir, "groups", grp.Name)

	placeholderName := "mtf" + config.NameIndexPlaceholder + "|免费A"
	results := []check.Result{
		{Proxy: map[string]any{"name": placeholderName, "type": "ss", "server": "1.1.1.1", "port": 443}},
		{Proxy: map[string]any{"name": placeholderName, "type": "ss", "server": "2.2.2.2", "port": 443}},
	}
	SaveGroup(grp, results, nil)

	allProxies := readProxies(t, filepath.Join(groupDir, "all.yaml"))
	if len(allProxies) != 2 {
		t.Fatalf("all.yaml 应有 2 个节点，实际 %d", len(allProxies))
	}
	names := make([]string, 0, len(allProxies))
	for _, p := range allProxies {
		m, _ := p.(map[string]any)
		names = append(names, m["name"].(string))
	}
	want := []string{"mtf|免费A", "mtf-1|免费A"}
	for i := range want {
		if names[i] != want[i] {
			t.Errorf("all.yaml 第 %d 个名字：期望 %q，实际 %q", i+1, want[i], names[i])
		}
	}

	rawData, err := os.ReadFile(filepath.Join(groupDir, "nodes-view.json"))
	if err != nil {
		t.Fatalf("nodes-view.json 缺失: %v", err)
	}
	if strings.Contains(string(rawData), config.NameIndexPlaceholder) {
		t.Errorf("产物里不应残留占位符（NUL 字符会让客户端解析失败）")
	}
	var view struct {
		Nodes []struct {
			Name string `json:"name"`
		} `json:"nodes"`
	}
	if err := json.Unmarshal(rawData, &view); err != nil {
		t.Fatalf("解析 nodes-view.json 失败: %v", err)
	}
	for _, n := range view.Nodes {
		if strings.Contains(n.Name, "\x00") {
			t.Errorf("节点名含 NUL：%q", n.Name)
		}
	}
}

// 序号必须跨可变标签连续编号（2026-12-13 修复）。
//
// 原实现拿「含占位符的完整名字」做分组键，于是 mtf|<idx>|机房 与
// mtf|<idx>|住宅 成了两个不同的键，各自从 1 重新计数，同一组里出现
// 两个 mtf-1。序号的语义是「整组第几个节点」，理应连续。
func TestIndexContinuesAcrossVariableTags(t *testing.T) {
	sep := "|"
	ph := config.NameIndexPlaceholder
	nodes := []map[string]any{
		{"name": "mtf" + ph + sep + "机房"},
		{"name": "mtf" + ph + sep + "住宅"},
		{"name": "mtf" + ph + sep + "商业"},
	}
	// 无法直接调用内部函数时退化为：构造后人工断言编号序列
	resolveIndexPlaceholders(nodes, sep)

	got := []string{nodes[0]["name"].(string), nodes[1]["name"].(string), nodes[2]["name"].(string)}
	// 与既有契约一致：首个节点是裸名，后续从 -1 起递增。
	// 关键是这三个节点**跨 ISP 连续编号**，而不是各自从 1 重来。
	want := []string{"mtf|机房", "mtf-1|住宅", "mtf-2|商业"}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("第 %d 个节点期望 %q，实际 %q（完整序列 %v）", i, want[i], got[i], got)
		}
	}
	// 不变式：整组序号互不重复
	seen := map[string]bool{}
	for _, n := range got {
		if seen[n] {
			t.Errorf("出现重复名字 %q（序列 %v）", n, got)
		}
		seen[n] = true
	}
}
