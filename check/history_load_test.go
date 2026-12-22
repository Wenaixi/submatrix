package check

import (
	"context"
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
	if config.Current() == nil {
		config.Store(&config.Config{})
	}
	original := config.Current().Clone()
	t.Cleanup(func() { config.Store(original) })

	outDir := t.TempDir()
	config.Mutate(func(c *config.Config) { c.OutputDir = outDir })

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
	if config.Current() == nil {
		config.Store(&config.Config{})
	}
	original := config.Current().Clone()
	t.Cleanup(func() { config.Store(original) })
	config.Mutate(func(c *config.Config) { c.OutputDir = t.TempDir() })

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

// TestHistoryChainLoadMergeDistributeKeepsScore 锁定完整链路：
// loadGroupHistory → mergeHistoryPoolWithGroup → distributeJobs → scoreAndRecycle。
// 历史节点的 history_score=12 与 raw_name 须存活到评分环节（success +1 后为 13，
// 若入站清洗删了 history_score 则只剩默认 10+1=11）；带标记才保留，
// 订阅源伪造的同名键一律删；标记本身在清洗后消失，不得进入回收池。
func TestHistoryChainLoadMergeDistributeKeepsScore(t *testing.T) {
	writeHistoryFixture(t, "gchain", `proxies:
- name: 🇭🇰香港HK²_1|免费A
  raw_name: HK-hy2-01
  type: hysteria2
  server: 1.1.1.1
  port: 443
  history_score: 12
  sub_url: https://example.com/history.yaml
`)

	hist := loadGroupHistory("gchain")
	if len(hist) != 1 {
		t.Fatalf("应读到 1 个历史节点，实际 %d", len(hist))
	}
	grp := config.ResolvedGroupConfig{Name: "gchain", CheckAlive: false}
	if config.Current() == nil {
		config.Store(&config.Config{})
	}
	pc := NewProxyChecker(2, grp)
	merged := mergeHistoryPoolWithGroupToken(nil, hist, grp, pc.trustedHistoryToken)
	if len(merged) != 1 {
		t.Fatalf("merge 后应有 1 个节点，实际 %d", len(merged))
	}
	if v, _ := merged[0][trustedHistoryKey].(string); v != pc.trustedHistoryToken || v == "" {
		t.Fatalf("merge 入组须打本实例随机令牌，实际 %v（实例令牌 %q）", merged[0][trustedHistoryKey], pc.trustedHistoryToken)
	}

	forged := map[string]any{
		"name": "fresh", "type": "hysteria2", "server": "2.2.2.2", "port": 443,
		"history_score": 20, "raw_name": "伪造原名", trustedHistoryKey: true,
		"sub_url": "https://example.com/fresh.yaml",
	}
	proxies := append(merged, forged)
	pc.pt = NewProgressTracker(len(proxies))
	pc.resultChan = make(chan Result, 10)
	pc.historyChan = make(chan map[string]any, 10)
	pc.aliveChan = make(chan *ProxyJob, 10)

	ctx := context.Background()
	pc.distributeJobs(proxies, ctx)

	recycled := map[string]map[string]any{}
	for len(pc.historyChan) > 0 {
		n := <-pc.historyChan
		if name, _ := n["name"].(string); name != "" {
			recycled[name] = n
		}
	}

	histNode, ok := recycled["HK-hy2-01"]
	if !ok {
		t.Fatalf("历史节点未回收进历史池，回收集合=%v", recycled)
	}
	if score, _ := histNode["history_score"].(int); score != 13 {
		t.Errorf("历史分 12 应被 scoreAndRecycle 读到（success +1 → 13），实际 %v", histNode["history_score"])
	}
	if raw, _ := histNode["raw_name"].(string); raw != "HK-hy2-01" {
		t.Errorf("raw_name 应还原且不丢，实际 %q", raw)
	}
	if _, exists := histNode[trustedHistoryKey]; exists {
		t.Errorf("可信标记 %q 不得进入回收池/产物", trustedHistoryKey)
	}

	freshNode, ok := recycled["fresh"]
	if !ok {
		t.Fatalf("新鲜节点未回收进历史池，回收集合=%v", recycled)
	}
	if score, _ := freshNode["history_score"].(int); score != 11 {
		t.Errorf("伪造分 20 应被删（默认 10 + success 1 → 11），实际 %v", freshNode["history_score"])
	}
	if _, exists := freshNode["raw_name"]; exists {
		t.Errorf("伪造 raw_name 应被删，实际 %v", freshNode["raw_name"])
	}
}

// TestSanitizeInboundStateTrustedHistory 锁定清洗口径分叉点：
// 标记值等于本实例随机令牌才保留两键；源端自带 bool_true 一律删两键（防伪造借道）。
func TestSanitizeInboundStateTrustedHistory(t *testing.T) {
	pc := &ProxyChecker{trustedHistoryToken: "test-token-abc123"}
	trusted := map[string]any{
		"name": "x", "type": "ss", trustedHistoryKey: "test-token-abc123",
		"history_score": 12, "raw_name": "真原名", "group_proxy": "http://evil:1",
	}
	pc.sanitizeInbound(trusted, false)
	if v, _ := trusted["history_score"].(int); v != 12 {
		t.Errorf("合法令牌节点 history_score 应保留 12，实际 %v", trusted["history_score"])
	}
	if trusted["raw_name"] != "真原名" {
		t.Errorf("合法令牌节点 raw_name 应保留，实际 %v", trusted["raw_name"])
	}
	if _, exists := trusted[trustedHistoryKey]; exists {
		t.Errorf("标记须在清洗时删除，不得下流")
	}
	if _, exists := trusted["group_proxy"]; exists {
		t.Errorf("group_proxy 恒删（组配置随后合法注入），实际仍在")
	}

	forged := map[string]any{
		"name": "y", "type": "ss", trustedHistoryKey: true,
		"history_score": 20, "raw_name": "伪造原名",
	}
	pc.sanitizeInbound(forged, false)
	if _, exists := forged["history_score"]; exists {
		t.Errorf("源端自带 _trusted_history=true 不得保留伪造分，实际 %v", forged["history_score"])
	}
	if _, exists := forged["raw_name"]; exists {
		t.Errorf("伪造标记不得保留伪造 raw_name")
	}
	if _, exists := forged[trustedHistoryKey]; exists {
		t.Errorf("伪造标记须删除")
	}

	guessed := map[string]any{
		"name": "z", "type": "ss", trustedHistoryKey: "guess-value",
		"history_score": 20, "raw_name": "猜测原名",
	}
	pc.sanitizeInbound(guessed, false)
	if _, exists := guessed["history_score"]; exists {
		t.Errorf("猜测令牌值不得保留伪造分")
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
