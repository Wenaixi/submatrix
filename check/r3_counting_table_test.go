package check

import (
	"context"
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// TestCountAliveFourPathsTable 锁定统一口径四路径（表驱动）：
// direct（免检直通）/ skipped（协议过滤直通）走真实 distributeJobs；
// !speedON 交棒取消与 speedON 成功走真实 abandonJob 配对回滚（job 构造与阶段
// recover 所用同一入口）。断言 aliveDone/aliveSuccess 与 available 分母一致。
func TestCountAliveFourPathsTable(t *testing.T) {
	setupDirect := func(t *testing.T, grp config.ResolvedGroupConfig) (*ProxyChecker, func()) {
		t.Helper()
		Available.Store(0)
		Successlimited.Store(false)
		pc := NewProxyChecker(5, grp)
		pc.pt = NewProgressTracker(5)
		pc.resultChan = make(chan Result, 10)
		pc.historyChan = make(chan map[string]any, 10)
		pc.aliveChan = make(chan *ProxyJob, 10)
		go func() { for range pc.resultChan {} }()
		go func() { for range pc.historyChan {} }()
		return pc, func() { Successlimited.Store(false) }
	}
	mkProxies := func(n int) []map[string]any {
		out := make([]map[string]any, 0, n)
		for i := 0; i < n; i++ {
			out = append(out, map[string]any{"name": "n", "type": "ss", "server": "1.1.1.1", "port": 443, "password": "pw"})
		}
		return out
	}

	// direct：Limit=2、5 节点 → aliveDone==2、available==2。
	t.Run("direct", func(t *testing.T) {
		grp := config.ResolvedGroupConfig{Name: "g", CheckAlive: false, SuccessLimit: 2}
		pc, done := setupDirect(t, grp)
		defer done()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		pc.distributeJobs(mkProxies(5), ctx)
		if got := pc.pt.aliveDone.Load(); got != 2 {
			t.Fatalf("direct aliveDone=%d，期望 2（占名额恰 2 次）", got)
		}
		if got := pc.available.Load(); got != 2 {
			t.Fatalf("direct available=%d，期望 2", got)
		}
		if pc.pt.aliveDone.Load() != pc.available.Load() {
			t.Fatalf("direct 分母不一致 aliveDone=%d available=%d", pc.pt.aliveDone.Load(), pc.available.Load())
		}
	})

	// skipped：协议过滤直通不占成功名额、不计 alive（旧断言期望 2 是错的：
	// skipped 的 _state 不是 alive，save 只把它写进 all-raw，占名额会挤掉真实 alive）。
	t.Run("skipped", func(t *testing.T) {
		grp := config.ResolvedGroupConfig{Name: "g", CheckAlive: true, SuccessLimit: 2, FilterProtocols: []string{"ss"}}
		pc, done := setupDirect(t, grp)
		defer done()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		pc.distributeJobs(mkProxies(5), ctx)
		if got := pc.pt.aliveDone.Load(); got != 0 {
			t.Fatalf("skipped aliveDone=%d，期望 0（不占名额、不计 alive）", got)
		}
		if got := pc.available.Load(); got != 0 {
			t.Fatalf("skipped available=%d，期望 0", got)
		}
	})

	// !speedON 交棒取消：已占名额并计活，abandon 应配对回滚 aliveDone 与 available。
	t.Run("nospeed_abandon_rollback", func(t *testing.T) {
		Available.Store(0)
		pc := &ProxyChecker{pt: NewProgressTracker(10), historyChan: make(chan map[string]any, 10)}
		job := &ProxyJob{Result: Result{Proxy: map[string]any{"name": "n1"}}}
		job.countedAvail.Store(true)
		pc.incrementAvailable()
		if !pc.tryCountAliveTrue(job) {
			t.Fatal("占名额后计活应成功恰一次")
		}
		if pc.tryCountAliveTrue(job) {
			t.Fatal("重复计活必须被旗拦截（恰一次）")
		}
		if pc.pt.aliveDone.Load() != 1 || pc.available.Load() != 1 {
			t.Fatalf("计活后 aliveDone=%d available=%d，期望各 1", pc.pt.aliveDone.Load(), pc.available.Load())
		}
		pc.abandonJob(job, "交棒取消", abandonStageMedia)
		if pc.pt.aliveDone.Load() != 0 || pc.available.Load() != 0 {
			t.Fatalf("abandon 后应同步回滚 aliveDone=%d available=%d，期望各 0", pc.pt.aliveDone.Load(), pc.available.Load())
		}
		// 二次 abandon 不重复回滚。
		pc.abandonJob(job, "交棒取消", abandonStageMedia)
		if pc.pt.aliveDone.Load() != 0 || pc.pt.aliveSuccess.Load() != 0 {
			t.Fatalf("二次 abandon 不得重复回滚 aliveDone=%d aliveSuccess=%d", pc.pt.aliveDone.Load(), pc.pt.aliveSuccess.Load())
		}
	})

	// speedON 成功：占名额计活一次且不重复；未占名额 abandon 不误减。
	t.Run("speedon_success_no_double", func(t *testing.T) {
		Available.Store(0)
		pc := &ProxyChecker{pt: NewProgressTracker(10), historyChan: make(chan map[string]any, 10)}
		job := &ProxyJob{Result: Result{Proxy: map[string]any{"name": "n2"}}}
		job.countedAvail.Store(true)
		pc.incrementAvailable()
		pc.tryCountAliveTrue(job)
		pc.tryCountAliveTrue(job) // 第二次必须空转
		if pc.pt.aliveDone.Load() != 1 || pc.pt.aliveSuccess.Load() != 1 {
			t.Fatalf("speedON 成功应计活恰一次，aliveDone=%d aliveSuccess=%d", pc.pt.aliveDone.Load(), pc.pt.aliveSuccess.Load())
		}
		job2 := &ProxyJob{Result: Result{Proxy: map[string]any{"name": "n3"}}}
		pc.abandonJob(job2, "交棒取消", abandonStageSpeed)
		if pc.pt.aliveDone.Load() != 1 {
			t.Fatalf("未占名额 job abandon 不应误减 aliveDone，实际 %d", pc.pt.aliveDone.Load())
		}
	})
}
