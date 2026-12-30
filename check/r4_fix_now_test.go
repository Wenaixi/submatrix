package check

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
	"github.com/Wenaixi/submatrix/utils"
	"github.com/oschwald/maxminddb-golang/v2"
)

// errRoundTripper 使真实 GetProxyCountry 的所有 HTTP 查询立即失败（确定性、
// 不走外网），用于触达 checkJobLocation 的真实 err/空国家分支。
type errRoundTripper struct{}

func (errRoundTripper) RoundTrip(_ *http.Request) (*http.Response, error) {
	return nil, errors.New("inject loc query failure")
}

// R8 check NEW-2：CHECK-04 真实查询失败分支（check.go:2490-2492）此前只有桩
// fn 返回枚举，从不走 fn=nil 的真实 checkJobLocation。本用例以必失败 Transport
// 驱动真实路径，断言三态=locQueryFailed、消费方不写 _state（放行按存活），
// 并锁「失败放行节点计 Unknown 一次」的 sum(geography)==alive_count 不变式。
func TestR8CheckJobLocationRealQueryFailed(t *testing.T) {
	prevNodeLoc := config.Current().NodeLoc
	config.Mutate(func(c *config.Config) { c.NodeLoc = []string{"US"} })
	defer func() { config.Mutate(func(c *config.Config) { c.NodeLoc = prevNodeLoc }) }()

	grp := config.ResolvedGroupConfig{Name: "g", MediaCheckTimeout: 1}
	job := &ProxyJob{Client: &ProxyClient{Client: &http.Client{Transport: errRoundTripper{}}}}
	job.Result.Proxy = map[string]any{"name": "node-unknown"}
	// fn=nil 走真实 checkJobLocation → 真实 GetProxyCountry → err/空国家
	if got := job.checkJobLocationSafe(grp, nil, context.Background(), nil); got != locQueryFailed {
		t.Fatalf("真实查询失败应返回 locQueryFailed，实际 %v", got)
	}
	// 消费方口径：仅 locNotAllowed 写 _state=skipped；locQueryFailed 不写、放行。
	if job.Result.Proxy["_state"] == "skipped" {
		t.Fatalf("查询失败放行不得写 _state=skipped，实际 %v", job.Result.Proxy)
	}
	// 不变式：无旗无角标名计 Unknown 一次，sum(geography)==alive_count。
	st := newAnalysisStats()
	applyNodeToStats(st, "node-unknown", "ss", 0, false, NodeTag{})
	sum := 0
	for _, v := range st.Countries {
		sum += v
	}
	if sum != st.Total || st.Countries["Unknown"] != 1 {
		t.Fatalf("失败节点应计 Unknown 一次且 sum==alive_count，sum=%d total=%d countries=%v", sum, st.Total, st.Countries)
	}
}

// CHECK-01a：入站伪造内部状态必须在本地清洗中剥离，再由本程序协议过滤写入。
func TestR4SanitizeInboundStateStripsForged(t *testing.T) {
	m := map[string]any{"name": "n", "skipped": true, "_state": "alive", "_state_reason": "forged"}
	sanitizeInboundState(m, false)
	for _, k := range []string{"skipped", "_state", "_state_reason"} {
		if _, ok := m[k]; ok {
			t.Fatalf("入站伪造键 %q 未剥离: %v", k, m)
		}
	}
	sanitizeInboundState(m, true)
	if m["skipped"] != true || m["_state"] != "skipped" {
		t.Fatalf("本程序协议过滤应写入 skipped/_state: %v", m)
	}
}

// CHECK-04：查询失败三态放行；panic 隔离也放行；确定性不在名单才 skipped。
func TestR4CheckJobLocationThreeState(t *testing.T) {
	grp := config.ResolvedGroupConfig{Name: "g", MediaCheckTimeout: 1}
	job := &ProxyJob{Client: &ProxyClient{Client: &http.Client{}}}
	if got := job.checkJobLocationSafe(grp, nil, context.Background(), func(_ *ProxyJob, _ config.ResolvedGroupConfig, _ *maxminddb.Reader, _ context.Context) locVerdict {
		return locQueryFailed
	}); got != locQueryFailed {
		t.Fatalf("查询失败应返回 locQueryFailed（消费方放行），实际 %v", got)
	}
	if got := job.checkJobLocationSafe(grp, nil, context.Background(), func(_ *ProxyJob, _ config.ResolvedGroupConfig, _ *maxminddb.Reader, _ context.Context) locVerdict {
		panic("inject")
	}); got != locQueryFailed {
		t.Fatalf("panic 应按查询失败放行，实际 %v", got)
	}
	// 真实路径（fn=nil）：全局 NodeLoc 为空 → locPass，不查地区。
	if got := job.checkJobLocationSafe(grp, nil, context.Background(), nil); got != locPass {
		t.Fatalf("无地区过滤应放行，实际 %v", got)
	}
	// 带过滤名单 + 不可达的 CfIP：GetProxyCountry 失败/空国家 → locQueryFailed。
	origCfg := config.Current()
	t.Cleanup(func() { config.Store(origCfg) })
	if config.Current() == nil {
		config.Store(&config.Config{})
	}
	cfg := config.Current().Clone()
	cfg.NodeLoc = []string{"HK"}
	config.Store(cfg)
	job.CfIP = "198.51.100.1"
	job.Result = Result{Proxy: map[string]any{"name": "probe"}}
	if got := job.checkJobLocationSafe(grp, nil, context.Background(), nil); got != locQueryFailed {
		t.Fatalf("带名单且查询失败应放行 locQueryFailed，实际 %v", got)
	}
	// 三态映射纯函数：旧实现若改成恒 locPass，这三条必红（NotAllowed 与 QueryFailed 都丢）。
	if got := applyLocVerdict(job, []string{"HK"}, "", "", "", "", errors.New("boom")); got != locQueryFailed {
		t.Fatalf("查询失败应放行，实际 %v", got)
	}
	if got := applyLocVerdict(job, []string{"HK"}, "", "", "", "", nil); got != locQueryFailed {
		t.Fatalf("空国家应放行，实际 %v", got)
	}
	if got := applyLocVerdict(job, []string{"HK"}, "JP", "1.2.3.4", "JP²", "", nil); got != locNotAllowed {
		t.Fatalf("不在名单应拦截，实际 %v", got)
	}
	if got := applyLocVerdict(job, []string{"HK"}, "HK", "1.2.3.4", "HK²", "住宅", nil); got != locPass || job.Result.Country != "HK" || job.Result.IP != "1.2.3.4" {
		t.Fatalf("命中名单应放行并写 Result，verdict=%v country=%q ip=%q", got, job.Result.Country, job.Result.IP)
	}
}

// CHECK-05：块只剩序号占位符时回退 raw→组名；空名原样回退链。
func TestR4EmptyBlockNameFallback(t *testing.T) {
	got := buildNameFromBlocks(nameBlockContext{
		separator: "|", groupName: "g1", rawName: "raw-1", country: "",
		blocks: []config.NameBlock{block(config.NameBlockCountry), block(config.NameBlockIndex)},
	})
	if strings.TrimSpace(strings.ReplaceAll(got, config.NameIndexPlaceholder, "")) == "" {
		t.Fatalf("[country,index]+国家空应回退原始名，得 %q", got)
	}
	if got := fallbackEmptyName("", "raw-1", "g1"); got != "raw-1" {
		t.Fatalf("应回退 raw_name，得 %q", got)
	}
	if got := fallbackEmptyName("", "", "g1"); got != "g1" {
		t.Fatalf("raw 空应回退组名，得 %q", got)
	}
	nodes := []map[string]any{{"name": ""}, {"name": "  "}, {"name": "node"}}
	utils.RenameDuplicateNodes(nodes)
	seen := map[string]bool{}
	for _, n := range nodes {
		name, _ := n["name"].(string)
		if strings.TrimSpace(name) == "" || seen[name] {
			t.Fatalf("空名兜底后仍空/重名: %v", nodes)
		}
		seen[name] = true
	}
}

// PLATFORM-2：err 轮单调合并正向证据；确定性轮覆盖累积。
func TestR4PlatformMergeMonotonic(t *testing.T) {
	if got := mergeRetryBool(false, true, errors.New("429")); !got {
		t.Fatal("err 轮 true 应被保留")
	}
	if got := mergeRetryBool(true, false, errors.New("502")); !got {
		t.Fatal("err 轮不应抹掉上一轮 true（旧实现红）")
	}
	if got := mergeRetryBool(true, false, nil); got {
		t.Fatal("确定性 false 应覆盖累积")
	}
	if got := mergeRetryBool(false, true, nil); !got {
		t.Fatal("确定性 true 应写入")
	}
}
