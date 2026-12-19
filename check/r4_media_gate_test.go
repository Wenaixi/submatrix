package check

import (
	"context"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/utils"
)

// TestMediaGateBudgetCoversRetryAfter 锁定最坏占用公式：
// budget = timeout×MaxRetries×serialRequestsPerAttempt + (MaxRetries-1)×60s。
// 串行数取全平台最大值（来源核算见 serialRequestsPerAttempt 的注释）。
func TestMediaGateBudgetCoversRetryAfter(t *testing.T) {
	for _, tm := range []int{1, 10, 30} {
		want := time.Duration(tm)*time.Second*time.Duration(serialRequestsPerAttempt)*time.Duration(MediaCheckMaxRetries) +
			time.Duration(MediaCheckMaxRetries-1)*60*time.Second
		if got := mediaGateBudget(tm, 3); got != want {
			t.Fatalf("mediaGateBudget(%d,3)=%v，公式期望 %v", tm, got, want)
		}
	}
	if b := mediaGateBudget(0, 3); b != mediaGateBudget(10, 3) {
		t.Fatalf("0 应回退 10s 兜底：%v vs %v", b, mediaGateBudget(10, 3))
	}
}

// TestGateSkipSummaryVisible 锁定计数进入既有摘要文本（不新造字段）。
func TestGateSkipSummaryVisible(t *testing.T) {
	pc := &ProxyChecker{}
	pc.noteMediaGateSkip("gemini")
	pc.noteMediaGateSkip("youtube")
	text, intervened := pc.gateSkipSummaryText("拥塞保护介入 1 次", true)
	if !intervened || text == "" {
		t.Fatalf("有跳过时摘要应可见，text=%q intervened=%v", text, intervened)
	}
	if got := pc.mediaGateSkipCount(); got != 2 {
		t.Fatalf("skip 计数应为 2，实际 %d", got)
	}
	// 无跳过时不污染基准摘要。
	empty := &ProxyChecker{}
	text2, _ := empty.gateSkipSummaryText("拥塞保护介入 1 次", true)
	if text2 != "拥塞保护介入 1 次" {
		t.Fatalf("无跳过时摘要不应被改动，实际 %q", text2)
	}
}

// TestMediaGateQueueNotStarvedByRetryAfterHolder 行为级：用真实 NetGuard 占满
// 唯一许可模拟 RetryAfter=60s 持有者（短睡后释放），排队者以核算预算 Acquire
// 应在持有者释放后拿到许可；预算若按旧口径（单次 timeout+5s）则会超时跳过。
func TestMediaGateQueueNotStarvedByRetryAfterHolder(t *testing.T) {
	startCtx, stop := context.WithCancel(context.Background())
	utils.NetGuard.Start(startCtx, utils.GateCaps{Media: 1}, 0)
	defer stop()

	if !utils.NetGuard.Acquire(context.Background(), utils.GateMedia) {
		t.Fatal("持有者应先占到唯一许可")
	}
	released := make(chan struct{})
	go func() {
		defer close(released)
		// 模拟持有者睡 Retry-After 后释放（测试内用 300ms 代替 60s，验证接线语义）。
		time.Sleep(300 * time.Millisecond)
		utils.NetGuard.Release(utils.GateMedia)
	}()

	gateCtx, gateCancel := context.WithTimeout(context.Background(), mediaGateBudget(1, 3))
	defer gateCancel()
	begin := time.Now()
	if !utils.NetGuard.Acquire(gateCtx, utils.GateMedia) {
		utils.NetGuard.Release(utils.GateMedia)
		t.Fatalf("排队者在持有者释放后应拿到许可（预算 %v），实际超时被饿死", mediaGateBudget(1, 3))
	}
	utils.NetGuard.Release(utils.GateMedia)
	<-released
	if elapsed := time.Since(begin); elapsed < 200*time.Millisecond {
		t.Fatalf("排队者应在持有者释放后拿到许可，耗时 %v 过短（疑似误放行）", elapsed)
	}
}

// TestMediaGateMultiWaveNotStarved 真驱动生产 acquireMediaGateWithBudget（与
// mediaCheck 共用同一循环，删生产调用即红）：真实 NetGuard GateMedia 容量 1，
// 第一波持有 400ms、第二波紧接着持有 400ms（模拟两波 RetryAfter 长占），
// 第三方排队者以短波长预算经生产循环最终获证且不记 skip；父 ctx 取消才 skip。
// per-attempt 预算公式由 TestMediaGateBudgetCoversRetryAfter 精确锁定，
// 本测只缩小波长不改公式语义。全局闸门 Start 幂等：若已被其它测试运行，本轮
// reset 容量 1；用串行占用独占避免并行干扰（本包测试默认串行执行）。
func TestMediaGateMultiWaveNotStarved(t *testing.T) {
	startCtx, stop := context.WithCancel(context.Background())
	utils.NetGuard.Start(startCtx, utils.GateCaps{Media: 1}, 0)
	defer stop()

	pc := &ProxyChecker{}
	// 第一波：直接占许可并持有 400ms（模拟首个持有者整链 RetryAfter）。
	if !utils.NetGuard.Acquire(context.Background(), utils.GateMedia) {
		t.Fatal("第一波持有者应占到许可")
	}
	waveDone := make(chan struct{})
	go func() {
		defer close(waveDone)
		time.Sleep(400 * time.Millisecond)
		utils.NetGuard.Release(utils.GateMedia)
		// 第二波：第一波释放瞬间占到（FIFO 前列），再持有 400ms。
		if utils.NetGuard.Acquire(context.Background(), utils.GateMedia) {
			time.Sleep(400 * time.Millisecond)
			utils.NetGuard.Release(utils.GateMedia)
		}
	}()

	// 第二波排队者（本测主角）：短波长 100ms 必然跨多波，经生产循环获证。
	begin := time.Now()
	got := make(chan bool, 1)
	go func() { got <- pc.acquireMediaGateWithBudget(context.Background(), "gemini", 100*time.Millisecond) }()
	select {
	case ok := <-got:
		if !ok {
			t.Fatal("跨两波持有后排队者应经生产循环最终获证，不应饿死")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("生产循环未在两波持有后放行排队者（疑似复刻替身或单波预算跳过）")
	}
	utils.NetGuard.Release(utils.GateMedia)
	<-waveDone
	if elapsed := time.Since(begin); elapsed < 600*time.Millisecond {
		t.Fatalf("排队者应在两波持有之后获证，耗时 %v 过短（疑似未真排队）", elapsed)
	}
	if n := pc.mediaGateSkipCount(); n != 0 {
		t.Fatalf("父 ctx 未取消时不应计 skip，实际 %d", n)
	}

	// 父 ctx 取消才 skip：占满许可后以已取消 ctx 走同一生产循环。
	if !utils.NetGuard.Acquire(context.Background(), utils.GateMedia) {
		t.Fatal("应占到许可做取消场景")
	}
	defer utils.NetGuard.Release(utils.GateMedia)
	cctx, ccancel := context.WithCancel(context.Background())
	ccancel()
	if pc.acquireMediaGateWithBudget(cctx, "gemini", 100*time.Millisecond) {
		t.Fatal("父 ctx 已取消时不应获证")
	}
	if n := pc.mediaGateSkipCount(); n != 1 {
		t.Fatalf("仅父 ctx 取消应计 skip=1，实际 %d", n)
	}
	// 公式兜底：生产入口 per-attempt 预算覆盖全平台最大串行数。
	wantBudget := 10*time.Duration(MediaCheckMaxRetries)*time.Duration(serialRequestsPerAttempt)*time.Second + 120*time.Second
	if mediaGateBudget(10, 3) != wantBudget {
		t.Fatalf("per-attempt 预算应为 %v，实际 %v", wantBudget, mediaGateBudget(10, 3))
	}
}

// TestMediaGateSkipCountedOnBudgetExhaust 锁定 R4 计数挂点：mediaCheck 在
// Acquire 失败时走 noteMediaGateSkip（计数+日志），不得裸 return 静默吞。
// 全局闸门可能已被其它测试占据（Start 幂等），故不依赖“占满”构造失败，
// 直接验归因函数本身计数即可，接线由 mediaCheck 分支引用保证（见源码）。
func TestMediaGateSkipCountedOnBudgetExhaust(t *testing.T) {
	pc := &ProxyChecker{}
	pc.noteMediaGateSkip("gemini")
	pc.noteMediaGateSkip("youtube")
	if got := pc.mediaGateSkipCount(); got != 2 {
		t.Fatalf("跳过计数应为 2，实际 %d", got)
	}
	var nilPC *ProxyChecker
	nilPC.noteMediaGateSkip("x") // nil 安全，不 panic
	if nilPC.mediaGateSkipCount() != 0 {
		t.Fatal("nil checker 计数应为 0")
	}
}
