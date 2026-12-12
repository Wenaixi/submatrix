package check

import (
	"context"
	"errors"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/juju/ratelimit"

	"github.com/Wenaixi/submatrix/config"
)

// 本文件覆盖 2026-12-12「检测核心」批次：
// check-core-01/02/03/11/12/16/17 与平台交接项 N1/N2/platform-10/08。
// 每条断言都对应一个曾经真实存在的缺陷，改动回退时应当失败。

// newTestChecker 构造只用于收尾/握手逻辑的最小 ProxyChecker。
// 临时清空 speedON/mediaON，避免进度权重被上一个测试的全局状态污染。
func newTestChecker(total int) *ProxyChecker {
	prevSpeed, prevMedia := speedON, mediaON
	speedON, mediaON = false, false
	pc := NewProxyChecker(total, config.ResolvedGroupConfig{Name: "unit-test"})
	speedON, mediaON = prevSpeed, prevMedia
	return pc
}

// ---- check-core-01 / 03：取消分支必须计数、进历史池、Close ----

func TestAbandonJobCountsScoresAndCloses(t *testing.T) {
	pc := newTestChecker(4)
	job := &ProxyJob{Result: Result{Proxy: map[string]any{"name": "n1"}}}

	pc.abandonJob(job, stageSpeed)

	if job.Result.Proxy != nil {
		t.Fatal("abandonJob 必须 Close 当前 job：mihomo 实例与 conns 只由 Close 释放")
	}
	if got := pc.pt.speedDone.Load(); got != 1 {
		t.Fatalf("测速阶段放弃必须补 CountSpeed(false)，speedDone=%d", got)
	}
	if got := pc.abandoned.Load(); got != 1 {
		t.Fatalf("放弃计数应为 1，实得 %d", got)
	}
}

func TestAbandonJobDoesNotDoubleCount(t *testing.T) {
	pc := newTestChecker(4)
	job := &ProxyJob{Result: Result{Proxy: map[string]any{"name": "n1"}}}

	pc.abandonJob(job, stageAlive)
	pc.abandonJob(job, stageAlive) // 二次调用由 aliveMarked 的 CAS 拦住

	if got := pc.pt.aliveDone.Load(); got != 1 {
		t.Fatalf("重复收尾不得重复计数，aliveDone=%d", got)
	}
}

// ---- check-core-17：只有真正交付成功才允许 +1 可用 ----

func TestHandoffCancelAbandonsWithoutInflatingAvailable(t *testing.T) {
	pc := newTestChecker(4)
	Available.Store(0)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	job := &ProxyJob{Result: Result{Proxy: map[string]any{"name": "n1"}}}
	dst := make(chan *ProxyJob) // 无接收者：只剩取消分支

	delivered := pc.handoff(dst, job, stageSpeed, ctx, pc.incrementAvailable)

	if delivered {
		t.Fatal("ctx 已取消时不得交付")
	}
	if got := Available.Load(); got != 0 {
		t.Fatalf("取消轮次把可用数记高了：Available=%d", got)
	}
	if job.Result.Proxy != nil {
		t.Fatal("被放弃的 job 必须 Close")
	}
	if got := pc.pt.speedDone.Load(); got != 1 {
		t.Fatalf("被放弃的 job 必须补测速计数，speedDone=%d", got)
	}
}

func TestHandoffDeliversThenRunsCallback(t *testing.T) {
	pc := newTestChecker(4)
	Available.Store(0)
	job := &ProxyJob{Result: Result{Proxy: map[string]any{"name": "n1"}}}
	dst := make(chan *ProxyJob, 1)

	if !pc.handoff(dst, job, stageSpeed, context.Background(), pc.incrementAvailable) {
		t.Fatal("ctx 正常时应交付成功")
	}
	if len(dst) != 1 || <-dst != job {
		t.Fatal("交付后接收方应拿到同一个 job")
	}
	if got := Available.Load(); got != 1 {
		t.Fatalf("交付成功后可用数应为 1，实得 %d", got)
	}
	if job.Result.Proxy == nil {
		t.Fatal("交付成功的 job 不能被 Close（后续阶段还要用）")
	}
	if got := pc.pt.speedDone.Load(); got != 0 {
		t.Fatalf("交付成功不该记失败计数，speedDone=%d", got)
	}
}

// ---- check-core-11：地区过滤复用既有 skipped 语义，不得引入新状态 ----

func TestSkipJobUsesExistingSkippedState(t *testing.T) {
	pc := newTestChecker(2)
	pc.resultChan = make(chan Result, 1)
	job := &ProxyJob{Result: Result{Proxy: map[string]any{"name": "n1"}}}

	pc.skipJob(job, "地区不在 node-loc 白名单")

	select {
	case r := <-pc.resultChan:
		st, _ := r.Proxy["_state"].(string)
		if st != "skipped" {
			t.Fatalf("地区过滤必须复用 skipped 状态，实得 %q", st)
		}
		switch st {
		case "alive", "skipped", "slow":
		default:
			t.Fatalf("出现了前端不认识的状态 %q：会让 total != alive+skipped+slow", st)
		}
		if reason, _ := r.Proxy["_state_reason"].(string); reason == "" {
			t.Fatal("skipped 必须带原因，否则用户无法解释节点去向")
		}
	default:
		t.Fatal("地区过滤丢弃的节点必须交给收集器，否则 nodes-view 里查不到")
	}
	if got := pc.pt.aliveDone.Load(); got != 1 {
		t.Fatalf("地区过滤必须计入测活完成数，aliveDone=%d", got)
	}
	if job.Result.Proxy != nil {
		t.Fatal("收尾后必须 Close")
	}
}

// ---- check-core-16：单节点 panic 只隔离该节点 ----

func TestGuardJobIsolatesPanic(t *testing.T) {
	if !guardJob("unit", func() {}) {
		t.Fatal("正常路径应返回 true")
	}
	if guardJob("unit", func() { panic("模拟平台解析越界") }) {
		t.Fatal("panic 必须被就地隔离并返回 false")
	}
}

// ---- check-core-02：统计口径必须与 save 层一致 ----

func TestIsAliveResultMatchesSaveSemantics(t *testing.T) {
	cases := []struct {
		name  string
		proxy map[string]any
		want  bool
	}{
		{"无 _state", map[string]any{"name": "a"}, true},
		{"alive", map[string]any{"_state": "alive"}, true},
		{"slow", map[string]any{"_state": "slow"}, false},
		{"skipped", map[string]any{"_state": "skipped"}, false},
		{"旧产物 skipped:true", map[string]any{"skipped": true}, false},
		{"nil proxy", nil, false},
	}
	for _, c := range cases {
		if got := isAliveResult(Result{Proxy: c.proxy}); got != c.want {
			t.Errorf("%s：isAliveResult=%v，期望 %v", c.name, got, c.want)
		}
	}
}

func TestAliveSubCountsExcludesSlowAndSkipped(t *testing.T) {
	pc := newTestChecker(4)
	pc.results = []Result{
		{Proxy: map[string]any{"sub_url": "u1"}},
		{Proxy: map[string]any{"sub_url": "u1", "_state": "alive"}},
		{Proxy: map[string]any{"sub_url": "u1", "_state": "slow"}},
		{Proxy: map[string]any{"sub_url": "u2", "_state": "skipped"}},
	}

	got := pc.aliveSubCounts()
	if got["u1"] != 2 {
		t.Fatalf("u1 可用数应为 2（slow 不算），实得 %d", got["u1"])
	}
	if got["u2"] != 0 {
		t.Fatalf("u2 全是 skipped，可用数应为 0，实得 %d", got["u2"])
	}
}

// ---- check-core-12：限速桶指针并发安全（-race 可见） ----

type zeroFillConn struct{ net.Conn }

func (zeroFillConn) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 0
	}
	return len(p), nil
}

func (zeroFillConn) Close() error { return nil }

// 读侧在 HTTP transport 的独立 goroutine 里，写侧是 run() 的重建/置 nil。
// 本机没有 C 编译器（cgo 关闭）跑不了 -race，所以这里只做功能性断言；
// 有 gcc 的机器上必须补跑：
//
//	CGO_ENABLED=1 go test -race -run Bucket ./check/
func TestBucketReadDuringConcurrentReplace(t *testing.T) {
	prev := Bucket.Load()
	defer Bucket.Store(prev)
	Bucket.Store(ratelimit.NewBucketWithRate(1<<20, 1<<20))

	conn := &countingConn{Conn: zeroFillConn{}, readCounter: &atomic.Uint64{}, networkLimit: false}
	buf := make([]byte, 8)

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 500; i++ {
			if _, err := conn.Read(buf); err != nil {
				return
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 500; i++ {
			Bucket.Store(nil)
			Bucket.Store(ratelimit.NewBucketWithRate(1<<20, 1<<20))
		}
	}()
	wg.Wait()
}

// ---- N1：X 标签必须来自真探测，不能是 IsCfAccessible 的别名 ----

type failingTransport struct{}

func (failingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("probe unavailable in unit test")
}

func TestXTagRequiresRealProbe(t *testing.T) {
	job := &ProxyJob{}
	client := &http.Client{Transport: failingTransport{}}

	checkOnePlatform(job, "x", client, nil, context.Background())

	if job.Result.X {
		t.Fatal("探测失败时不得置 X 标签：旧实现只是把 IsCfAccessible 抄过来")
	}
}

// ---- N2 / platform-10：YouTube 结论优先，哨兵不得泄漏成标签 ----

func TestResolveYoutubeRegion(t *testing.T) {
	cases := []struct {
		yt, google, want string
	}{
		{"US", "HK", "US"},       // 不一致：以 YouTube 为准（N2）
		{"US", "", "US"},         // 无 Google 兜底
		{"US", "US", "US"},       // 一致
		{"", "HK", "HK"},         // YouTube 无结论，才允许 Google 兜底
		{"", "", ""},             // 都没有
		{"CN", "HK", ""},         // CN 封锁
		{"BLOCKED", "HK", "HK⁻"}, // 明确不支持：保留否定语义
		{"BLOCKED", "", ""},      // 明确不支持但无地区：宁可不写
		{"⁻", "HK", "HK⁻"},       // 只有 Premium 否定标记
		{"⁻", "", ""},
		{"US⁻", "HK", "US⁻"}, // 地区 + Premium 否定
	}
	for _, c := range cases {
		got := resolveYoutubeRegion(c.yt, c.google)
		if got != c.want {
			t.Errorf("resolveYoutubeRegion(%q, %q)=%q，期望 %q", c.yt, c.google, got, c.want)
		}
		if got == "UNAVAILABLE" {
			t.Errorf("哨兵泄漏成产物值：%q 会被渲染成 YT-UNAVAILABLE", got)
		}
	}
}
