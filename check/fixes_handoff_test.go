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
	pc := &ProxyChecker{pt: NewProgressTracker(10)}
	job := &ProxyJob{Result: Result{Proxy: map[string]any{"name": "n1"}}}
	if !job.countedAvail.CompareAndSwap(false, true) {
		t.Fatal("countedAvail CAS 应成功")
	}
	pc.incrementAvailable()
	if pc.available.Load() != 1 || Available.Load() != 1 {
		t.Fatalf("计数后应为 1，实例=%d 包级=%d", pc.available.Load(), Available.Load())
	}
	// 已成功计数（用 countedAvail 记录真实状态），交棒到媒体时取消：走真实收尾路径。
	pc.abandonJob(job, "test", abandonStageMedia)
	if pc.available.Load() != 0 || Available.Load() != 0 {
		t.Fatalf("abandon 后计数应回退到 0，实例=%d 包级=%d", pc.available.Load(), Available.Load())
	}
	// 第二次 abandon 同一个 job 不应二次递减。
	pc.abandonJob(job, "test", abandonStageMedia)
	if pc.available.Load() != 0 || Available.Load() != 0 {
		t.Fatalf("二次 abandon 不应改变计数，实例=%d 包级=%d", pc.available.Load(), Available.Load())
	}
	// 未计数 job abandon 不应把计数减成负数/下溢。
	job2 := &ProxyJob{Result: Result{Proxy: map[string]any{"name": "n2"}}}
	pc.abandonJob(job2, "test", abandonStageSpeed)
	if pc.available.Load() != 0 || Available.Load() != 0 {
		t.Fatalf("未计数 abandon 不应改变计数，实例=%d 包级=%d", pc.available.Load(), Available.Load())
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
