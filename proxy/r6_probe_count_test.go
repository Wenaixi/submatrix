package proxies

import (
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// R6：预检 total 必须与实检返回长度同口径（清洗 + 跨源去重）。
// 两段重复的本地内容在实检里只留 1 个节点，预检不得报 2。
func TestR6ProbeTotalMatchesFetch(t *testing.T) {
	withGlobalOpts(t, config.Config{})
	line := "ss://YWVzLTI1Ni1nY206cGFzcw@example.com:8388#dup"
	grp := config.ResolvedGroupConfig{Name: "r6-dup", LocalContent: line + "\n\n" + line}

	_, total := ProbeGroupSources(grp)
	res, err := FetchGroupProxies(grp)
	if err != nil {
		t.Fatalf("拉取失败: %v", err)
	}
	nodes := res.Nodes
	if len(nodes) != 1 {
		t.Fatalf("两段重复内容应去重为 1，得到 %d", len(nodes))
	}
	if total != len(nodes) {
		t.Fatalf("预检 total=%d 与实检长度=%d 不一致", total, len(nodes))
	}
}

// R6：畸形节点与重复节点在计数前就被剔除，不会被算成「可拉取」。
func TestR6CleanAndDedupNodes(t *testing.T) {
	got := cleanAndDedupNodes([]map[string]any{
		nil,
		{"type": ""},
		{"type": "invalid", "server": "1.1.1.1"},
		{"type": "http", "server": "1.1.1.1", "port": 80},
		{"type": "http", "server": "1.1.1.1", "port": 80, "name": "dup"},
	})
	if len(got) != 1 {
		t.Fatalf("畸形与重复节点应清洗为 1，得到 %d: %v", len(got), got)
	}
}

// R6：清洗阶段丢掉的畸形节点必须计进预检失败数。
// 实检把它们计入 invalid 并写进 ErrMsg，预检此前只报 0 节点纯成功。
func TestR6ProbeReportsCleanedFailures(t *testing.T) {
	withGlobalOpts(t, config.Config{})
	grp := config.ResolvedGroupConfig{
		Name:         "r6-invalid",
		LocalContent: "proxies:\n  - name: bad\n    type: http\n    server: \"\"\n    port: 0\n",
	}
	results, total := ProbeGroupSources(grp)
	if len(results) != 1 {
		t.Fatalf("应有 1 条结果，得到 %+v", results)
	}
	if results[0].FailedNodes < 1 {
		t.Fatalf("一个畸形节点时预检 FailedNodes 应 >=1，得到 %+v", results[0])
	}
	if total != 0 {
		t.Fatalf("无可用节点时 total 应为 0，得到 %d", total)
	}
}
