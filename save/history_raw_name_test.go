package save

// 往返集成测试：SaveGroup 写出的 history.yaml，经 check.loadGroupHistory
// 读回后必须还原成机场原始名。
//
// 背景：history.yaml 里存的 name 是上一轮**成品名**（如 🇭🇰香港HK²_1|免费A），
// 读取端只在 raw_name 存在时才用它覆盖 name。若落盘时把 raw_name 剥掉，
// 成品名就会被当成原始名喂回命名链：块模式的 rawName 块（check.go 的 origName）
// 与 NodePrefix 分支会在成品名上再拼一次前缀/后缀，名字越滚越长。
//
// 为什么用 go:linkname 调读取端：
// loadGroupHistory 在 check 包内未导出，而 save 的测试不能放进 check 包
// （本次改动范围只在 save/）。在测试里复制一份读取逻辑等于第二份实现，
// 证明不了真实链路。check 已被 save 的生产代码导入，符号必然在测试二进制里。

import (
	"path/filepath"
	"testing"
	_ "unsafe"

	"github.com/Wenaixi/submatrix/config"
)

//go:linkname loadGroupHistoryForTest github.com/Wenaixi/submatrix/check.loadGroupHistory
func loadGroupHistoryForTest(groupName string) []map[string]any

// TestSaveGroupHistoryRoundTripRestoresRawName 锁定「落盘保留 raw_name → 读回还原原名」整条链。
func TestSaveGroupHistoryRoundTripRestoresRawName(t *testing.T) {
	outDir := saveGroupTestEnv(t)
	grp := config.ResolvedGroupConfig{Name: "hist-roundtrip", RulePreset: config.RulePresetDirectPure}
	finishedName := "🇭🇰香港HK²_1|免费A"
	history := []map[string]any{{
		"name":          finishedName,
		"raw_name":      "HK-hy2-01",
		"type":          "hysteria2",
		"server":        "1.1.1.1",
		"port":          443,
		"history_score": 8,
		"_state":        "slow",
		"_state_reason": "速度不达标",
	}}
	SaveGroup(grp, nil, history)

	// 第一段：落盘产物本身必须带 raw_name。
	persisted := readProxies(t, filepath.Join(outDir, "groups", grp.Name, "history.yaml"))
	if len(persisted) != 1 {
		t.Fatalf("history.yaml 应含 1 个节点，实际 %d", len(persisted))
	}
	node, _ := persisted[0].(map[string]any)
	if raw, _ := node["raw_name"].(string); raw != "HK-hy2-01" {
		t.Errorf("history.yaml 必须保留 raw_name=HK-hy2-01，实际 %v", node["raw_name"])
	}

	// 第二段：经真实读取端读回，名字必须还原成原始名。
	got := loadGroupHistoryForTest(grp.Name)
	if len(got) != 1 {
		t.Fatalf("loadGroupHistory 应读回 1 个节点，实际 %d", len(got))
	}
	if name, _ := got[0]["name"].(string); name != "HK-hy2-01" {
		t.Errorf("名字应经 raw_name 还原为 HK-hy2-01，实际 %q（成品名被当成原始名会滚雪球）", name)
	}
	// 内部状态照旧不能进 history.yaml：skipped 会让下一轮把它当过滤节点直通。
	if _, exists := got[0]["skipped"]; exists {
		t.Errorf("skipped 不应出现在历史节点里，实际 %v", got[0]["skipped"])
	}
	if _, exists := node["_state"]; exists {
		t.Errorf("_state 不应落盘，实际 %v", node["_state"])
	}
}
