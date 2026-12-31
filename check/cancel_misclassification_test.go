package check

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/config"
	"github.com/metacubex/mihomo/constant"
	"github.com/oschwald/maxminddb-golang/v2"
)

// stageTestConfig 给阶段测试一个确定的全局配置，并在结束时还原。
func stageTestConfig(t *testing.T) {
	t.Helper()
	prev := config.Current()
	config.Store(&config.Config{ProgressMode: "stage"})
	t.Cleanup(func() { config.Store(prev) })
}

// blockingUntilCancelTransport 让测活请求一直挂到 ctx 取消才失败，
// 用于复现「测活在途被取消」——CheckAliveWithFallback 因 ctx 取消返回 false。
type blockingUntilCancelTransport struct {
	started chan struct{}
	once    sync.Once
}

// namedOnlyProxy 只实现 Name，用来满足 checkAlive 失败日志里
// job.Client.mProxy.Name() 的调用；其余方法沿嵌入接口（测试路径不调用）。
type namedOnlyProxy struct{ constant.Proxy }

func (namedOnlyProxy) Name() string { return "test-node" }
func (namedOnlyProxy) Close() error { return nil }

func (tr *blockingUntilCancelTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	tr.once.Do(func() { close(tr.started) })
	<-req.Context().Done()
	return nil, req.Context().Err()
}

// TestAliveInFlightCancelScoresUntested 锁定：在途测活被取消时按 untested 收尾，
// 保留历史分而不是当成 alive_fail 扣 2 分。
//
// 构造：测活请求由自定义 Transport 挂起，等它真正发出后再 cancel 父 ctx。
// 先能红：去掉 !isAlive 分支里的 checkCtxDone(ctx) 判断，节点会被记成
// alive_fail，history_score 由 10 变成 8。
func TestAliveInFlightCancelScoresUntested(t *testing.T) {
	stageTestConfig(t)
	prevSpeed, prevMedia := speedON, mediaON
	speedON, mediaON = false, false
	t.Cleanup(func() { speedON, mediaON = prevSpeed, prevMedia })

	pc := NewProxyChecker(1, config.ResolvedGroupConfig{Name: "g"})
	pc.historyChan = make(chan map[string]any, 4)
	pc.resultChan = make(chan Result, 4)

	tr := &blockingUntilCancelTransport{started: make(chan struct{})}
	job := &ProxyJob{
		Client: &ProxyClient{Client: &http.Client{Transport: tr}, mProxy: namedOnlyProxy{}},
		Result: Result{Proxy: map[string]any{
			"name":          "hist-node",
			"type":          "ss",
			"sub_url":       "http://127.0.0.1:8199/group/g/history.yaml",
			"history_score": 10,
		}},
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pc.aliveChan <- job
	close(pc.aliveChan)
	done := make(chan struct{})
	go func() {
		pc.runAliveStage(ctx, nil)
		close(done)
	}()

	select {
	case <-tr.started:
	case <-time.After(5 * time.Second):
		t.Fatal("测活请求未发出（夹具/环境问题）")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("runAliveStage 未在取消后结束")
	}

	select {
	case n := <-pc.historyChan:
		score, _ := n["history_score"].(int)
		if score != 10 {
			t.Fatalf("在途测活被取消应记 untested 保留历史分 10，实际 %d（被当成 alive_fail 扣分了吗）", score)
		}
	default:
		t.Fatal("取消回收的历史节点应进入 historyChan")
	}
}

// TestSpeedInFlightCancelDoesNotMarkSlow 锁定：测速在途被取消时不得写成 slow 投递。
//
// 构造：本地测速服务器收到请求后挂起，等它收到后再 cancel 父 ctx，
// 让 CheckSpeed 因 ctx 取消失败返回 err——旧实现把它判成“速度不达标”，
// 回滚名额后写 _state=slow 并投递 resultChan。
// 先能红：去掉 CheckSpeed 之后的 checkCtxDone(ctx) 分支，resultChan 会多出一条 slow。
func TestSpeedInFlightCancelDoesNotMarkSlow(t *testing.T) {
	started := make(chan struct{})
	var once sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() { close(started) })
		<-r.Context().Done()
	}))
	defer srv.Close()

	pc, job := speedStagePC(t, srv.URL+"/speed")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pc.speedChan <- job
	close(pc.speedChan)
	done := make(chan struct{})
	go func() {
		pc.runSpeedStage(ctx, cancel)
		close(done)
	}()

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("测速请求未发出（夹具/环境问题）")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("runSpeedStage 未在取消后结束")
	}

	if n := len(pc.resultChan); n != 0 {
		r := <-pc.resultChan
		t.Fatalf("在途测速被取消不得写成 slow 投递，实际投递 %d 条（_state=%v）", n, r.Proxy["_state"])
	}
	assertCountsZero(t, pc, "测速在途取消")
}

// TestMediaCancelDuringRenameDoesNotDeliver 锁定：媒体阶段在 updateProxyName
// 期间被取消时不得再投递成功结果。
//
// 构造：注入 locInfoQuery，在它被调用时 cancel 父 ctx——恰好落在 1458 的
// 「投递前复查」之后、updateProxyName 返回之前。旧实现在改名后直接
// scoreAndRecycle(success) + deliveredAvail.Store(true) + 发送 resultChan。
// 先能红：去掉 updateProxyName 之后的 checkCtxDone(ctx) 分支，results 会是 1。
func TestMediaCancelDuringRenameDoesNotDeliver(t *testing.T) {
	stageTestConfig(t)
	prevSpeed, prevMedia := speedON, mediaON
	speedON, mediaON = false, false
	t.Cleanup(func() { speedON, mediaON = prevSpeed, prevMedia })

	Available.Store(0)
	pc := &ProxyChecker{
		grp: config.ResolvedGroupConfig{
			Name:       "g",
			MediaCheck: true, // 让 updateProxyName 进入位置查询分支（needLocInfo 为真）
		},
		pt:              NewProgressTracker(1),
		mediaChan:       make(chan *ProxyJob, 4),
		resultChan:      make(chan Result, 4),
		historyChan:     make(chan map[string]any, 4),
		mediaConcurrent: 1,
	}
	job := &ProxyJob{
		Client: &ProxyClient{Client: &http.Client{}},
		Result: Result{Proxy: map[string]any{"name": "n", "type": "ss"}},
	}
	job.countedAvail.Store(true)
	pc.incrementAvailable()
	pc.tryCountAliveTrue(job)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	orig := locInfoQuery
	locInfoQuery = func(_ *http.Client, _ *maxminddb.Reader, _ context.Context, _, _ string, _ bool, _ string) (string, string, string, string, error) {
		cancel() // 模拟改名过程中（位置查询）检测被取消
		return "", "", "", "", nil
	}
	defer func() { locInfoQuery = orig }()

	pc.mediaChan <- job
	close(pc.mediaChan)
	pc.runMediaStageAndCollect(nil, ctx, cancel)

	if n := len(pc.results); n != 0 {
		t.Fatalf("改名窗口内被取消的节点不得投递成功结果，实际 results=%d", n)
	}
	assertCountsZero(t, pc, "媒体改名窗口取消")
}

// TestFinishAliveFailureCountsOnceAndAppliesScoreState 是收尾助手自身的契约测试：
// 同一 job 重复调用只计一次非存活；untested 保留历史分，alive_fail 扣 2 分。
func TestFinishAliveFailureCountsOnceAndAppliesScoreState(t *testing.T) {
	stageTestConfig(t)
	pc := &ProxyChecker{
		pt:          NewProgressTracker(2),
		historyChan: make(chan map[string]any, 4),
	}
	newJob := func(name string) *ProxyJob {
		return &ProxyJob{
			Client: &ProxyClient{Client: &http.Client{}},
			Result: Result{Proxy: map[string]any{
				"name":          name,
				"type":          "ss",
				"sub_url":       "http://127.0.0.1:8199/group/g/history.yaml",
				"history_score": 10,
			}},
		}
	}

	untested := newJob("untested-node")
	pc.finishAliveFailure(untested, "untested")
	pc.finishAliveFailure(untested, "untested") // CAS 应激屏蔽第二次
	if got := pc.pt.aliveDone.Load(); got != 1 {
		t.Fatalf("同一 job 的 aliveDone 只能计一次，实际 %d", got)
	}
	if n := <-pc.historyChan; n["history_score"] != 10 {
		t.Fatalf("untested 应保留历史分 10，实际 %v", n["history_score"])
	}

	failed := newJob("failed-node")
	pc.finishAliveFailure(failed, "alive_fail")
	if n := <-pc.historyChan; n["history_score"] != 8 {
		t.Fatalf("alive_fail 应扣 2 分（10→8），实际 %v", n["history_score"])
	}
}
