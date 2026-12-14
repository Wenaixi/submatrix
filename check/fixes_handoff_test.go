package check

import (
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

func TestYoutubeRegionPrefersMeasured(t *testing.T) {
	cases := []struct{ yt, google, want string }{
		{"US", "JP", "US"},
		{"", "JP", ""},
		{"CN", "JP", ""},
		{"JP", "", "JP"},
		{"HK", "HK", "HK"},
	}
	for _, c := range cases {
		if got := resolveYoutubeRegion(c.yt, c.google); got != c.want {
			t.Fatalf("yt=%q google=%q: got %q want %q", c.yt, c.google, got, c.want)
		}
	}
}

func TestAbandonCountedJobRollsBackAvailable(t *testing.T) {
	Available.Store(0)
	pc := &ProxyChecker{}
	job := &ProxyJob{Result: Result{Proxy: map[string]any{"name": "n1"}}}
	pc.incrementAvailable()
	if pc.available.Load() != 1 || Available.Load() != 1 {
		t.Fatalf("计数后应为 1，实例=%d 包级=%d", pc.available.Load(), Available.Load())
	}
	// 模拟测速成功已计数、交棒到媒体时取消：走生产收尾路径，断言计数回退不虚增。
	pc.abandonJob(job, "test", true)
	if pc.available.Load() != 0 || Available.Load() != 0 {
		t.Fatalf("abandon 后计数应回退到 0，实例=%d 包级=%d", pc.available.Load(), Available.Load())
	}
	// 未计数 job abandon 不应把计数减成负数/下溢。
	job2 := &ProxyJob{Result: Result{Proxy: map[string]any{"name": "n2"}}}
	pc.abandonJob(job2, "test", false)
	if pc.available.Load() != 0 || Available.Load() != 0 {
		t.Fatalf("未计数 abandon 不应改变计数，实例=%d 包级=%d", pc.available.Load(), Available.Load())
	}
	// 包级为 0 时 counted=true 也不能下溢。
	job3 := &ProxyJob{Result: Result{Proxy: map[string]any{"name": "n3"}}}
	pc.abandonJob(job3, "test", true)
	if Available.Load() != 0 {
		t.Fatalf("包级计数不应下溢，got %d", Available.Load())
	}
}

func TestEmptyBlocksFallbackKeepsOrigName(t *testing.T) {
	grp := config.ResolvedGroupConfig{Name: "g", NameBlocks: []config.NameBlock{{Type: "unknown"}}}
	if len(grp.EffectiveNameBlocks()) != 0 {
		t.Fatalf("未知块应被过滤为空")
	}
	pc := &ProxyChecker{grp: grp}
	res := &Result{Proxy: map[string]any{"name": "orig-node"}}
	pc.updateProxyName(res, &ProxyClient{}, 0, nil, "", "", nil)
	if res.Proxy["name"] != "orig-node" {
		t.Fatalf("空块回退应保留原始名，got %v", res.Proxy["name"])
	}
}
