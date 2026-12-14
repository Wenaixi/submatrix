package check

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// 这些测试锁定「继承历史节点」链路的两个关键契约（2026-12-14）。
//
// 背景：history.yaml 每轮都落盘，但改动前**没有任何代码把它读回来**，
// 于是这条链路实际是断的，use-history-result 开关只进日志、不产生行为。
// 接入读取之后，两个地方最容易写错，各自都会静默产出错误结果：
//   1. 内部标记没清 → skipped 节点被当成「协议过滤」直接放行，伪造通过
//   2. 名字没还原 → 上一轮的成品名当原始名再拼一遍，名字滚雪球

// writeHistoryFixture 在临时产物目录下写一份 history.yaml。
func writeHistoryFixture(t *testing.T, groupName, body string) {
	t.Helper()
	if config.GlobalConfig == nil {
		config.GlobalConfig = &config.Config{}
	}
	original := *config.GlobalConfig
	t.Cleanup(func() { *config.GlobalConfig = original })

	outDir := t.TempDir()
	config.GlobalConfig.OutputDir = outDir

	dir := filepath.Join(outDir, "groups", groupName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("建目录失败: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "history.yaml"), []byte(body), 0o644); err != nil {
		t.Fatalf("写 history.yaml 失败: %v", err)
	}
}

// TestLoadGroupHistoryClearsInternalState 锁定内部标记被清掉。
//
// 若 skipped / _state 原样带进新一轮，distributeJobs 会把该节点当成
// 「协议命中过滤」直接放行到 resultChan —— 它不会被测活，却会出现在
// all.yaml 里，等于把「上轮失败」伪造成「本轮通过」。
func TestLoadGroupHistoryClearsInternalState(t *testing.T) {
	writeHistoryFixture(t, "g1", `proxies:
- name: 🇭🇰香港HK²_1|免费A
  raw_name: HK-hy2-01
  type: hysteria2
  server: 1.1.1.1
  port: 443
  history_score: 12
  _state: skipped
  _state_reason: 协议命中过滤
  skipped: true
`)

	got := loadGroupHistory("g1")
	if len(got) != 1 {
		t.Fatalf("应读到 1 个历史节点，实际 %d", len(got))
	}
	n := got[0]
	for _, key := range []string{"_state", "_state_reason", "skipped"} {
		if _, exists := n[key]; exists {
			t.Errorf("内部标记 %q 必须被清除，否则会被当成过滤节点直通", key)
		}
	}
	// history_score 必须保留：scoreAndRecycle 靠它给节点续命
	if score, ok := n["history_score"].(int); !ok || score != 12 {
		t.Errorf("history_score 应保留为 12，实际 %v", n["history_score"])
	}
}

// TestLoadGroupHistoryRestoresRawName 锁定名字还原。
//
// history.yaml 存的是上一轮**成品名**（🇭🇰香港HK²_1|免费A）。若直接当原始名
// 喂给命名链，新一轮会把国家/角标/后缀再拼一遍，产出
// 🇭🇰香港HK²_1|免费A|HK²|免费A 这种滚雪球名字。
func TestLoadGroupHistoryRestoresRawName(t *testing.T) {
	writeHistoryFixture(t, "g2", `proxies:
- name: 🇭🇰香港HK²_1|免费A
  raw_name: HK-hy2-01
  type: hysteria2
  server: 1.1.1.1
  port: 443
  history_score: 8
`)

	got := loadGroupHistory("g2")
	if len(got) != 1 {
		t.Fatalf("应读到 1 个历史节点，实际 %d", len(got))
	}
	if name, _ := got[0]["name"].(string); name != "HK-hy2-01" {
		t.Errorf("名字应还原为 raw_name（HK-hy2-01），实际 %q", name)
	}
}

// TestLoadGroupHistoryMissingFileIsNotAnError 锁定「没有历史文件」是正常情况：
// 首次检测、上一轮零可用时都不该产生错误或 panic。
func TestLoadGroupHistoryMissingFileIsNotAnError(t *testing.T) {
	if config.GlobalConfig == nil {
		config.GlobalConfig = &config.Config{}
	}
	original := *config.GlobalConfig
	t.Cleanup(func() { *config.GlobalConfig = original })
	config.GlobalConfig.OutputDir = t.TempDir()

	if got := loadGroupHistory("no-such-group"); len(got) != 0 {
		t.Errorf("缺失文件应返回空列表，实际 %d 条", len(got))
	}
	if got := loadGroupHistory(""); len(got) != 0 {
		t.Errorf("空组名应返回空列表，实际 %d 条", len(got))
	}
}

// TestMergeHistoryPoolDedupesByFingerprint 锁定去重方向：
// 本轮订阅源带来的节点优先，历史池只补本轮没有的。
func TestMergeHistoryPoolDedupesByFingerprint(t *testing.T) {
	current := []map[string]any{
		{"name": "fresh-1", "type": "ss", "server": "1.1.1.1", "port": 443, "password": "pw"},
	}
	history := []map[string]any{
		// 与 current 同一物理节点（指纹相同），应被丢弃
		{"name": "stale-1", "type": "ss", "server": "1.1.1.1", "port": 443, "password": "pw"},
		// 新节点，应被补入
		{"name": "old-only", "type": "ss", "server": "2.2.2.2", "port": 443, "password": "pw2"},
	}

	got := mergeHistoryPool(current, history)
	if len(got) != 2 {
		t.Fatalf("应合并出 2 个节点（1 本轮 + 1 历史），实际 %d", len(got))
	}
	names := map[string]bool{}
	for _, n := range got {
		names[n["name"].(string)] = true
	}
	if !names["fresh-1"] {
		t.Error("本轮节点必须保留")
	}
	if names["stale-1"] {
		t.Error("与本轮同指纹的历史节点应被丢弃，用本轮的新鲜数据")
	}
	if !names["old-only"] {
		t.Error("本轮没有的历史节点应被补入")
	}
}

// TestMergeHistoryPoolEmptyHistory 锁定空历史池不改变候选集。
func TestMergeHistoryPoolEmptyHistory(t *testing.T) {
	current := []map[string]any{{"name": "a", "type": "ss", "server": "1.1.1.1", "port": 1}}
	got := mergeHistoryPool(current, nil)
	if len(got) != 1 {
		t.Fatalf("空历史池不应改变候选集，实际 %d 条", len(got))
	}
}
