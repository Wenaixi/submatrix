package check

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// TestDirectCountAliveAfterTryIncrementRealPath 锁定 R3 行为级接线：
// 驱动真实 distributeJobs 免检直通（CheckAlive=false、SuccessLimit=2、5 节点），
// 断言 aliveDone 不超过 2 —— 把 CountAlive 挪回 tryIncrementAvailable 之前，
// 达限的 3 个节点会虚计入分母，本测必红。
func TestDirectCountAliveAfterTryIncrementRealPath(t *testing.T) {
	Available.Store(0)
	Successlimited.Store(false)
	defer Successlimited.Store(false)
	grp := config.ResolvedGroupConfig{Name: "g", CheckAlive: false, SuccessLimit: 2}
	pc := NewProxyChecker(5, grp)
	pc.pt = NewProgressTracker(5)
	pc.resultChan = make(chan Result, 10)
	pc.historyChan = make(chan map[string]any, 10)
	pc.aliveChan = make(chan *ProxyJob, 10)

	go func() {
		for range pc.historyChan {
		}
	}()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	proxies := make([]map[string]any, 0, 5)
	for i := 0; i < 5; i++ {
		proxies = append(proxies, map[string]any{"name": "n", "type": "ss", "server": "1.1.1.1", "port": 443, "password": "pw"})
	}
	pc.distributeJobs(proxies, ctx)

	// distributeJobs 同步返回（worker 池局部 wg），直通计数与结果投递已落定。
	// resultChan 缓冲 10 足够容纳全部投递，故不另起排空协程以核对结果数。
	if got := pc.pt.aliveDone.Load(); got != 2 {
		t.Fatalf("aliveDone=%d，期望恰 2（SuccessLimit）：达限节点不应计入分母（CountAlive 须在 tryIncrement 成功后）", got)
	}
	if got := pc.pt.aliveSuccess.Load(); got != 2 {
		t.Fatalf("aliveSuccess=%d，期望恰 2（SuccessLimit）", got)
	}
	if got := pc.available.Load(); got != 2 {
		t.Fatalf("available=%d，期望恰 2", got)
	}
	if got := len(pc.resultChan); got != 2 {
		t.Fatalf("直通结果数=%d，期望恰 2", got)
	}
}

// TestSkippedDoesNotConsumeSuccessLimit 锁定 skipped 直通的正确口径。
//
// 旧断言（aliveDone==SuccessLimit、available==SuccessLimit、只投递 SuccessLimit 条）
// 固化的是错误语义：skipped 节点的 _state 是 skipped，save 只把 _state=alive 写进
// all.yaml，analysis_stats 也不把它当 alive。它根本不是 alive，却先占 SuccessLimit
// 名额并 CountAlive(true)，后果是默认 filter-protocols [http] + success-limit 100 时
// 真实 alive 被 abandon，超限的 skipped 又进不了 all-raw，与 save「全量保留」的承诺
// 冲突。
//
// 正确语义：skipped 不占名额、不计 alive，只单独计进度；结果全部投递（all-raw 全量）。
func TestSkippedDoesNotConsumeSuccessLimit(t *testing.T) {
	Available.Store(0)
	AliveCount.Store(0)
	Processed.Store(0)
	Successlimited.Store(false)
	defer Successlimited.Store(false)
	grp := config.ResolvedGroupConfig{Name: "g", CheckAlive: true, SuccessLimit: 2, FilterProtocols: []string{"ss"}}
	pc := NewProxyChecker(5, grp)
	pc.pt = NewProgressTracker(5)
	pc.resultChan = make(chan Result, 10)
	pc.historyChan = make(chan map[string]any, 10)
	pc.aliveChan = make(chan *ProxyJob, 10)

	go func() {
		for range pc.historyChan {
		}
	}()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	proxies := make([]map[string]any, 0, 5)
	for i := 0; i < 5; i++ {
		proxies = append(proxies, map[string]any{"name": "n", "type": "ss", "server": "1.1.1.1", "port": 443, "password": "pw"})
	}
	pc.distributeJobs(proxies, ctx)

	if got := pc.pt.aliveDone.Load(); got != 0 {
		t.Fatalf("skipped 不得计 aliveDone，实际 %d", got)
	}
	if got := pc.pt.aliveSuccess.Load(); got != 0 {
		t.Fatalf("skipped 不得计 aliveSuccess，实际 %d", got)
	}
	if got := pc.available.Load(); got != 0 {
		t.Fatalf("skipped 不得占 SuccessLimit 名额，available=%d", got)
	}
	if got := AliveCount.Load(); got != 0 {
		t.Fatalf("skipped 不得计入全局 AliveCount，实际 %d", got)
	}
	if got := Processed.Load(); got != 0 {
		t.Fatalf("skipped 不得计入全局 Processed（测活分母），实际 %d", got)
	}
	if got := pc.pt.skippedDone.Load(); got != 5 {
		t.Fatalf("skippedDone=%d，期望 5（独立进度计数）", got)
	}
	if got := len(pc.resultChan); got != 5 {
		t.Fatalf("skipped 结果数=%d，期望 5（全部投递，all-raw 全量保留）", got)
	}
}

// TestDeliveredAvailStoreBeforeSendAST：辅助断言，deliveredAvail.Store 必须
// 出现在 pc.resultChan <- job.Result 发送语句之前（顺序错位即红）。
// 行为级主断言由上面两条真实分发测试承担，本测只作顺序护栏。
// 注意：全文件第一个 resultChan 发送在 distributeJobs（在前），与本测无关；
// 必须限定在 runMediaStageAndCollect 函数体内找发送点。
func TestDeliveredAvailStoreBeforeSendAST(t *testing.T) {
	data, err := os.ReadFile("check.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(data)
	fnStart := strings.Index(src, "func (pc *ProxyChecker) runMediaStageAndCollect")
	if fnStart < 0 {
		t.Fatal("未找到 runMediaStageAndCollect")
	}
	body := src[fnStart:]
	storeIdx := strings.Index(body, "job.deliveredAvail.Store(true)")
	sendIdx := strings.Index(body, "pc.resultChan <- job.Result")
	if storeIdx < 0 || sendIdx < 0 {
		t.Fatalf("函数体内未找到接线：Store 位置=%d 发送位置=%d", storeIdx, sendIdx)
	}

	// 发送点之前必须存在 Store，且二者相邻在同一个投递代码块内（距离有限）。
	if storeIdx > sendIdx {
		t.Fatalf("deliveredAvail.Store(true) 须在发送前（当前在后，窗口未消除）")
	}
	if sendIdx-storeIdx > 2000 {
		t.Fatalf("Store 与发送距离过远（%d 字符），疑似不在同一投递块", sendIdx-storeIdx)
	}
}
