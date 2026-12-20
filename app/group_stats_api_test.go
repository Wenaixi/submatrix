package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/config"
	proxies "github.com/Wenaixi/submatrix/proxy"
	"github.com/gin-gonic/gin"
)

type statsRespSource struct {
	Source    string         `json:"source"`
	Total     int            `json:"total"`
	Alive     int            `json:"alive"`
	Skipped   int            `json:"skipped"`
	Slow      int            `json:"slow"`
	Protocols map[string]int `json:"protocols"`
}

type statsRespGroup struct {
	Total        int               `json:"total"`
	Alive        int               `json:"alive"`
	Skipped      int               `json:"skipped"`
	Slow         int               `json:"slow"`
	HasData      bool              `json:"hasData"`
	SourcesKnown bool              `json:"sourcesKnown"`
	Sources      []statsRespSource `json:"sources"`
}

type statsResp struct {
	Groups map[string]statsRespGroup `json:"groups"`
}

func writeStatsFixture(t testing.TB, dir, group string, body string) {
	t.Helper()
	gd := filepath.Join(dir, "groups", group)
	if err := os.MkdirAll(gd, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(gd, "nodes-view.json"), []byte(body), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
}

// TestGroupStatsAggregatesSources 锁定 /api/groups/stats 的契约：
//   - 配置的 URL 按 CanonicalSourceKey 去重后先列出（0 节点也在）；
//   - 本地内容条目为 local://<组名>；节点里额外出现的来源追加在后；
//   - 每源统计 total/alive/skipped/slow 与协议分布；
//   - 缺失或损坏的 nodes-view 不 500，hasData=false 且来源为零统计；
//   - 旧版无 source 的节点只保留分组总量，sourcesKnown=false；
//   - 响应绝不含配置里的查询串 token。
func TestGroupStatsAggregatesSources(t *testing.T) {
	old := config.GlobalConfig
	t.Cleanup(func() { config.GlobalConfig = old })
	gin.SetMode(gin.TestMode)

	dir := t.TempDir()
	config.GlobalConfig = &config.Config{
		OutputDir:  dir,
		ListenPort: ":18199",
		Groups: []config.GroupConfig{
			{Name: "g1", URLs: []string{"https://example.com/sub?token=supersecret", "/group/upstream/all.yaml"}},
			{Name: "g2", LocalContent: "ss://example"},
			{Name: "g3", URLs: []string{"https://missing.example.com/feed?token=abc"}},
			{Name: "g4", URLs: []string{"https://corrupt.example.com/feed"}},
			{Name: "g5", URLs: []string{"https://legacy.example.com/feed"}},
		},
	}
	// 必须在设置测试用 ListenPort 之后计算：站内相对引用的净键包含当前监听入口。
	relKey := proxies.CanonicalSourceKey("/group/upstream/all.yaml")

	g1 := map[string]any{
		"group": "g1", "total": 5, "alive": 3, "skipped": 1, "slow": 1,
		"nodes": []map[string]any{
			{"name": "a", "type": "vless", "state": "alive", "source": "https://example.com/sub"},
			{"name": "b", "type": "vless", "state": "alive", "source": "https://example.com/sub"},
			{"name": "c", "type": "ss", "state": "skipped", "source": "https://example.com/sub"},
			{"name": "d", "type": "trojan", "state": "slow", "source": relKey},
			{"name": "e", "type": "hysteria2", "state": "alive", "source": "https://extra.example.com/other?token=leakme"},
		},
	}
	b1, _ := json.Marshal(g1)
	writeStatsFixture(t, dir, "g1", string(b1))

	g2 := map[string]any{
		"group": "g2", "total": 2, "alive": 1, "skipped": 1, "slow": 0,
		"nodes": []map[string]any{
			{"name": "l1", "type": "ss", "state": "alive", "source": "local://g2"},
			{"name": "l2", "type": "ss", "state": "skipped", "source": "local://g2"},
		},
	}
	b2, _ := json.Marshal(g2)
	writeStatsFixture(t, dir, "g2", string(b2))

	writeStatsFixture(t, dir, "g4", "{not-json")

	// 旧版 nodes-view：节点没有 source 字段。
	g5 := map[string]any{
		"group": "g5", "total": 3, "alive": 2, "skipped": 1, "slow": 0,
		"nodes": []map[string]any{
			{"name": "old1", "type": "ss", "state": "alive"},
			{"name": "old2", "type": "ss", "state": "alive"},
			{"name": "old3", "type": "ss", "state": "skipped"},
		},
	}
	b5, _ := json.Marshal(g5)
	writeStatsFixture(t, dir, "g5", string(b5))

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/groups/stats", nil)
	(&App{}).getGroupStats(c)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "supersecret") || strings.Contains(w.Body.String(), "leakme") || strings.Contains(w.Body.String(), "?token=") {
		t.Fatalf("响应不应包含配置里的查询串 token: %s", w.Body.String())
	}
	var resp statsResp
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应失败: %v\n%s", err, w.Body.String())
	}

	g := resp.Groups["g1"]
	if !g.HasData || !g.SourcesKnown || g.Total != 5 || g.Alive != 3 || g.Skipped != 1 || g.Slow != 1 {
		t.Fatalf("g1 总量不符: %+v", g)
	}
	if len(g.Sources) != 3 {
		t.Fatalf("g1 应有 3 个来源，实际 %+v", g.Sources)
	}
	if g.Sources[0].Source != "https://example.com/sub" || g.Sources[0].Total != 3 ||
		g.Sources[0].Alive != 2 || g.Sources[0].Skipped != 1 || g.Sources[0].Slow != 0 ||
		g.Sources[0].Protocols["vless"] != 2 || g.Sources[0].Protocols["ss"] != 1 {
		t.Errorf("g1 来源[0]不符: %+v", g.Sources[0])
	}
	if g.Sources[1].Source != relKey || g.Sources[1].Total != 1 || g.Sources[1].Slow != 1 ||
		g.Sources[1].Protocols["trojan"] != 1 {
		t.Errorf("g1 来源[1]（站内相对引用）不符: %+v", g.Sources[1])
	}
	if g.Sources[2].Source != "https://extra.example.com/other" || g.Sources[2].Total != 1 || g.Sources[2].Alive != 1 {
		t.Errorf("g1 来源[2]（额外来源）不符: %+v", g.Sources[2])
	}

	g2r := resp.Groups["g2"]
	if !g2r.HasData || !g2r.SourcesKnown || len(g2r.Sources) != 1 || g2r.Sources[0].Source != "local://g2" ||
		g2r.Sources[0].Total != 2 || g2r.Sources[0].Alive != 1 || g2r.Sources[0].Skipped != 1 ||
		g2r.Sources[0].Protocols["ss"] != 2 {
		t.Errorf("g2 本地来源统计不符: %+v", g2r)
	}

	g3r := resp.Groups["g3"]
	if g3r.HasData || g3r.SourcesKnown || g3r.Total != 0 || len(g3r.Sources) != 1 ||
		g3r.Sources[0].Source != "https://missing.example.com/feed" || g3r.Sources[0].Total != 0 {
		t.Errorf("缺失文件应返回零统计与配置来源: %+v", g3r)
	}

	g4r := resp.Groups["g4"]
	if g4r.HasData || g4r.SourcesKnown || len(g4r.Sources) != 1 || g4r.Sources[0].Source != "https://corrupt.example.com/feed" {
		t.Errorf("损坏文件应安全降级: %+v", g4r)
	}

	g5r := resp.Groups["g5"]
	if !g5r.HasData || g5r.SourcesKnown || g5r.Total != 3 || g5r.Alive != 2 ||
		len(g5r.Sources) != 1 || g5r.Sources[0].Total != 0 {
		t.Errorf("旧版无 source 文件应保留总量且 sourcesKnown=false: %+v", g5r)
	}
}

// TestNodesViewCacheInvalidatesOnStat 锁定 nodes-view 的「路径 + mtime + size」缓存：
// 两者都没变时复用上次解析结果，任一变化都必须重新解析。
func TestNodesViewCacheInvalidatesOnStat(t *testing.T) {
	p := filepath.Join(t.TempDir(), "nodes-view.json")
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatalf("写文件失败: %v", err)
		}
	}
	// 两份内容等长，才能只靠 mtime 判定失效（否则 size 变化会掩盖结论）。
	first := `{"total":1,"alive":1,"nodes":[{"state":"slow","source":"a","type":"ss"}]}`
	second := `{"total":2,"alive":0,"nodes":[{"state":"dead","source":"b","type":"tt"}]}`
	if len(first) != len(second) {
		t.Fatalf("测试前提：两份内容必须等长")
	}

	write(first)
	st, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if v, _, ok := loadNodesView(p); !ok || v.Total != 1 {
		t.Fatalf("首次解析不符: ok=%v total=%d", ok, v.Total)
	}

	// 等长内容覆盖后把 mtime 拨回原值：应命中缓存，看到旧结果。
	write(second)
	if err := os.Chtimes(p, st.ModTime(), st.ModTime()); err != nil {
		t.Fatal(err)
	}
	if v, _, _ := loadNodesView(p); v.Total != 1 {
		t.Fatalf("mtime/size 未变时应命中缓存，实际 total=%d", v.Total)
	}

	// 拨动 mtime：必须重新解析。
	later := st.ModTime().Add(time.Second)
	if err := os.Chtimes(p, later, later); err != nil {
		t.Fatal(err)
	}
	if v, _, _ := loadNodesView(p); v.Total != 2 {
		t.Fatalf("mtime 变化后应重新解析，实际 total=%d", v.Total)
	}
}

// BenchmarkNodesViewLoad 对比 1 万节点产物的两种取数方式：
// 缓存命中（只 Stat + 取快照）vs 每次整份读盘并 Unmarshal（改造前的做法）。
func BenchmarkNodesViewLoad(b *testing.B) {
	dir := b.TempDir()
	nodes := make([]map[string]any, 0, 10000)
	for i := 0; i < 10000; i++ {
		nodes = append(nodes, map[string]any{
			"name":   fmt.Sprintf("n-%d", i),
			"type":   "vless",
			"state":  "alive",
			"source": fmt.Sprintf("https://src.example.com/%d", i%5),
		})
	}
	body, err := json.Marshal(map[string]any{"total": len(nodes), "alive": len(nodes), "nodes": nodes})
	if err != nil {
		b.Fatal(err)
	}
	writeStatsFixture(b, dir, "g1", string(body))
	path := filepath.Join(dir, "groups", "g1", "nodes-view.json")
	loadNodesView(path) // 预热缓存

	b.Run("缓存命中", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			loadNodesView(path)
		}
	})
	b.Run("每次读盘解析", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			data, err := os.ReadFile(path)
			if err != nil {
				b.Fatal(err)
			}
			var v nodesViewFile
			if err := json.Unmarshal(data, &v); err != nil {
				b.Fatal(err)
			}
		}
	})
}
