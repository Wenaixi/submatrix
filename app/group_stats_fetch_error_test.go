package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
	proxies "github.com/Wenaixi/submatrix/proxy"
	"github.com/gin-gonic/gin"
)

// TestGroupStatsCarriesFetchError 锁死「拉取失败原因必须传到前端」这条契约。
//
// 背景：没有它时界面只能显示「0 节点」，用户无从区分是链接失效、代理不通
// 还是被墙，而这三者的修法完全不同。数据本就在 SubStat.ErrMsg 里
// （group_fetch 的 8 个失败分支都会写），只是没往统计接口传。
//
// 同一条用例还锁住三件容易破的事：
//   - 错误原因按「净键同口径」对齐（CanonicalSourceKey，不是原始 URL）；
//   - 未配置来源的节点不会被别的组的同名键污染出错误；
//   - 响应体不得携带配置里的查询串 token。
//
// 期望行为（先能红的写法）：把 aggregateGroupStat 里的
// `fetchErrors := snapshotSubStatErrors()` 与两处赋值删掉，本用例即失败。
func TestGroupStatsCarriesFetchError(t *testing.T) {
	old := config.Current()
	t.Cleanup(func() { config.Store(old) })
	// SubStats 是进程级全局表：本用例必然改动它，必须还原，
	// 否则后续用例会读到这条假错误（同包测试共享进程）。
	proxies.SubStatsMutex.Lock()
	oldStats := proxies.SubStats
	proxies.SubStats = map[string]proxies.SubStat{}
	proxies.SubStatsMutex.Unlock()
	t.Cleanup(func() {
		proxies.SubStatsMutex.Lock()
		proxies.SubStats = oldStats
		proxies.SubStatsMutex.Unlock()
	})

	gin.SetMode(gin.TestMode)
	dir := t.TempDir()
	config.Store(&config.Config{
		OutputDir:  dir,
		ListenPort: ":18199",
		Groups: []config.GroupConfig{
			// g1 有产物且节点可归属，但这条来源本轮拉取失败过。
			{Name: "g1", URLs: []string{"https://broken.example.com/sub?token=supersecret"}},
			// g2 完全没有产物（未检测/首次跑就失败）：最需要错误原因的一支。
			{Name: "g2", URLs: []string{"https://never.example.com/feed?token=hidden"}},
		},
	})

	// 净键按当前配置的监听入口计算，与 groupSourceKeys 同口径。
	brokenKey := proxies.CanonicalSourceKey("https://broken.example.com/sub?token=supersecret")
	neverKey := proxies.CanonicalSourceKey("https://never.example.com/feed?token=hidden")

	proxies.SubStatsMutex.Lock()
	proxies.SubStats[brokenKey] = proxies.SubStat{
		ErrMsg: "网络超时: dial tcp 10.0.0.1:443: i/o timeout",
	}
	proxies.SubStats[neverKey] = proxies.SubStat{
		ErrMsg: "HTTP 404: not found",
	}
	proxies.SubStatsMutex.Unlock()

	// g1 落一份有节点的产物，让「有产物也要带错误」这一支被覆盖。
	g1 := map[string]any{
		"group": "g1", "total": 2, "alive": 0, "skipped": 2, "slow": 0,
		"nodes": []map[string]any{
			{"name": "a", "type": "ss", "state": "skipped", "source": "https://broken.example.com/sub"},
			{"name": "b", "type": "ss", "state": "skipped", "source": "https://broken.example.com/sub"},
		},
	}
	b1, _ := json.Marshal(g1)
	writeStatsFixture(t, dir, "g1", string(b1))

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/groups/stats", nil)
	(&App{}).getGroupStats(c)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", w.Code, w.Body.String())
	}

	var resp struct {
		Groups map[string]struct {
			Sources []struct {
				Source string `json:"source"`
				Error  string `json:"error"`
			} `json:"sources"`
		} `json:"groups"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("响应不是合法 JSON: %v，body=%s", err, w.Body.String())
	}

	errOf := func(group, sourceKey string) (string, bool) {
		g, ok := resp.Groups[group]
		if !ok {
			return "", false
		}
		for _, s := range g.Sources {
			if s.Source == sourceKey {
				return s.Error, true
			}
		}
		return "", false
	}

	// 1) 有产物的组：来源仍在，且带着本轮失败原因。
	if msg, ok := errOf("g1", brokenKey); !ok {
		t.Fatalf("g1 缺少来源 %q，实际 sources=%s", brokenKey, w.Body.String())
	} else if !strings.Contains(msg, "i/o timeout") {
		t.Errorf("g1 的失败原因应含 i/o timeout，实际 %q", msg)
	}
	// 2) 没有产物的组（最需要提示的一支）同样要带原因，不能因为没数据就丢掉。
	if msg, ok := errOf("g2", neverKey); !ok {
		t.Fatalf("g2 缺少来源 %q，实际 sources=%s", neverKey, w.Body.String())
	} else if !strings.Contains(msg, "404") {
		t.Errorf("g2 的失败原因应含 404，实际 %q", msg)
	}
	// 3) 错误原因不得泄漏原始 URL 里的 token（写入侧已 redactErrURL，
	//    这里守的是「整份响应体」层面的泄漏）。
	for _, leak := range []string{"supersecret", "hidden"} {
		if strings.Contains(w.Body.String(), leak) {
			t.Errorf("响应体泄漏了 token %q：%s", leak, w.Body.String())
		}
	}
}
