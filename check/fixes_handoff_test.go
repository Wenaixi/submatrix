package check

import (
	"context"
	"net/http"
	"testing"

	"github.com/Wenaixi/submatrix/config"
	"github.com/oschwald/maxminddb-golang/v2"
)

// TestLocationQueryTriggerNarrowed 固化 2026-12-20 的条件收窄：
// ISP 关闭时 ISPTag 恒为空（ISPModeOf 返回 off，finalizeAnalysis 随即清空），
// 不能把它当作「位置缺失」再查一次完整位置；国家缺失时仍要查。
func TestLocationQueryTriggerNarrowed(t *testing.T) {
	orig := locInfoQuery
	defer func() { locInfoQuery = orig }()

	cases := []struct {
		name    string
		isp     bool
		country string
		want    int // 期望的位置查询调用次数
	}{
		{"ISP 关闭且已有国家", false, "US", 0},
		{"ISP 关闭但国家缺失", false, "", 1},
		{"ISP 开启且 ISP 标签缺失", true, "US", 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			calls := 0
			locInfoQuery = func(_ *http.Client, _ *maxminddb.Reader, _ context.Context, _, _ string, _ bool, _ string) (string, string, string, string, error) {
				calls++
				return "", "", "", "", nil
			}
			pc := &ProxyChecker{grp: config.ResolvedGroupConfig{Name: "g", MediaCheck: true, ISPCheck: c.isp}}
			res := &Result{Country: c.country, Proxy: map[string]any{"name": "n"}}
			pc.updateProxyName(res, &ProxyClient{Client: &http.Client{}}, 0, nil, "", "", context.Background())
			if calls != c.want {
				t.Fatalf("位置查询调用 %d 次, want %d", calls, c.want)
			}
		})
	}
}

// TestCountryWithoutTagBoundary 覆盖 2026-12-20 收窄的边界组合：
// Country 非空、CountryCodeTag 为空、ISPCheck 关闭。
//
// 真实来源：applyLocVerdict 只要求 country 非空就写入 Result，
// 而 GetProxyCountry 的兜底返回允许 loc 有值、code 为空
// （只有成功路径才要求两者同时非空），所以该组合确实可达。
//
// 期望：旧条件里的 res.ISPTag == "" 在 ISP 关闭时恒真，会再查一次完整位置
// 并可能补上角标；新实现直接跳过，角标保持为空（EnhancedTag 时只是少一个
// 角标，不会产出错误角标）。ISP 开启时行为不变：仍会查询且只补缺失项。
func TestCountryWithoutTagBoundary(t *testing.T) {
	// 第一步：证明来源组合。位置过滤命中时写入 Country，角标原样（可为空）。
	job := &ProxyJob{Result: Result{Proxy: map[string]any{"name": "n"}}}
	if v := applyLocVerdict(job, []string{"US"}, "US", "203.0.113.9", "", "", nil); v != locPass {
		t.Fatalf("命中名单应放行，实际 verdict=%v", v)
	}
	if job.Result.Country != "US" || job.Result.CountryCodeTag != "" {
		t.Fatalf("来源组合应为 Country=US、角标为空，实际 %q/%q", job.Result.Country, job.Result.CountryCodeTag)
	}

	// 第二步：ISP 关闭时不再为「可能补全角标」重查，已有值一律保留。
	orig := locInfoQuery
	defer func() { locInfoQuery = orig }()
	calls := 0
	locInfoQuery = func(_ *http.Client, _ *maxminddb.Reader, _ context.Context, _, _ string, _ bool, _ string) (string, string, string, string, error) {
		calls++
		return "JP", "198.51.100.7", "JP²", "", nil
	}
	pc := &ProxyChecker{grp: config.ResolvedGroupConfig{Name: "g", MediaCheck: true}}
	res := &Result{Country: "US", CountryCodeTag: "", Proxy: map[string]any{"name": "n"}}
	pc.updateProxyName(res, &ProxyClient{Client: &http.Client{}}, 0, nil, "", "", context.Background())
	if calls != 0 {
		t.Fatalf("ISP 关闭时不应重查位置，实际 %d 次", calls)
	}
	if res.Country != "US" || res.CountryCodeTag != "" {
		t.Fatalf("跳过重查后应保留原值，实际 %q/%q", res.Country, res.CountryCodeTag)
	}

	// 第三步：对照 ISP 开启。同一组合必须查询，且只补缺失的角标、不覆盖已有国家。
	pc.grp.ISPCheck = true
	pc.updateProxyName(res, &ProxyClient{Client: &http.Client{}}, 0, nil, "", "", context.Background())
	if calls != 1 {
		t.Fatalf("ISP 开启且标签缺失时应查一次，实际 %d 次", calls)
	}
	if res.Country != "US" || res.CountryCodeTag != "JP²" {
		t.Fatalf("只补缺失项：应保持 Country=US 并补上角标 JP²，实际 %q/%q", res.Country, res.CountryCodeTag)
	}
}

// TestLocationQueryTriggersWhenBadgeConsumed 固化 2026-12-20 补查条件的第三项：
// ISP 关闭时不再无条件重查，但 EnhancedTag 真的会把角标拼进名字时，
// 角标缺失仍必须补查一次；角标不会被消费的组合一律不查。
func TestLocationQueryTriggersWhenBadgeConsumed(t *testing.T) {
	orig := locInfoQuery
	defer func() { locInfoQuery = orig }()

	cases := []struct {
		name string
		grp  config.ResolvedGroupConfig
		want int // 期望的位置查询调用次数
	}{
		{
			name: "旧命名：EnhancedTag 消费角标且角标缺失",
			grp:  config.ResolvedGroupConfig{Name: "g", EnhancedTag: true},
			want: 1,
		},
		{
			name: "旧命名：UnifyName 优先，角标不会被消费",
			grp:  config.ResolvedGroupConfig{Name: "g", EnhancedTag: true, UnifyName: true},
			want: 0,
		},
		{
			name: "块模式：country 块存在且 EnhancedTag 开启",
			grp: config.ResolvedGroupConfig{Name: "g", EnhancedTag: true,
				NameBlocks: []config.NameBlock{{Type: config.NameBlockCountry}}},
			want: 1,
		},
		{
			name: "块模式：没有 country 块，角标不会被消费",
			grp: config.ResolvedGroupConfig{Name: "g", EnhancedTag: true,
				NameBlocks: []config.NameBlock{{Type: config.NameBlockGroupName}}},
			want: 0,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			calls := 0
			locInfoQuery = func(_ *http.Client, _ *maxminddb.Reader, _ context.Context, _, _ string, _ bool, _ string) (string, string, string, string, error) {
				calls++
				return "JP", "198.51.100.7", "JP²", "", nil
			}
			pc := &ProxyChecker{grp: c.grp}
			res := &Result{Country: "US", Proxy: map[string]any{"name": "n"}}
			pc.updateProxyName(res, &ProxyClient{Client: &http.Client{}}, 0, nil, "", "", context.Background())
			if calls != c.want {
				t.Fatalf("位置查询调用 %d 次, want %d", calls, c.want)
			}
			if c.want == 1 && (res.Country != "US" || res.CountryCodeTag != "JP²") {
				t.Fatalf("只补缺失项：应保持 Country=US 并补角标 JP²，实际 %q/%q", res.Country, res.CountryCodeTag)
			}
		})
	}
}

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
