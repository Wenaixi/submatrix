package utils

import (
	"context"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// waitGuardIdle 等后台探针协程退出（running 归 false）。
// probe 启动时仍会读取 ngProbeTargets / ngDialContext 这两个包级测试注入点，
// 测试若在协程存活时直接恢复它们，会与那次读取构成数据竞争（-race 实测）。
// stopGen 在锁内把 running 置 false，故此处的原子读提供了可靠的同步点。
func waitGuardIdle(t *testing.T, g *netGuard) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for g.running.Load() {
		if time.Now().After(deadline) {
			t.Fatalf("netGuard 后台探针未在期限内退出")
		}
		time.Sleep(time.Millisecond)
	}
}

// 跨轮语义：上轮探测成功过（everOK=true），新一轮 Start 复位 everOK=false 后，
// 若本轮探针全失败，WaitSettled 应在首轮失败后按「探针不可用」立即返回，
// 而不是沿用上轮成功标记白等满整个 maxWait。
// 探针目标指向已关闭监听的回环端口，恒定连不上，不依赖外网。
func TestNetGuardWaitSettledAcrossRounds(t *testing.T) {
	origTargets := ngProbeTargets
	g := &netGuard{}
	ctx, cancel := context.WithCancel(context.Background())
	// 先取消并等后台探针退出，再恢复包级注入点，否则与 probe 的快照读构成数据竞争。
	defer func() {
		cancel()
		waitGuardIdle(t, g)
		ngProbeTargets = origTargets
	}()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skipf("本机无法监听探针端口: %v", err)
	}
	closedAddr := ln.Addr().String()
	_ = ln.Close() // 关闭后该端口恒定 refused，探针必全失败
	ngProbeTargets = []string{closedAddr}

	g.everOK.Store(true) // 上轮探测成功过的残留状态

	g.Start(ctx, GateCaps{}, 0)

	// Start 同步段必须已复位 everOK（后台探针全失败不会再置 true）。
	if g.everOK.Load() {
		t.Fatal("Start 未复位 everOK：上轮成功标记带入本轮，WaitSettled 会误判探针可用")
	}

	// 本轮曾拥塞过（everDegraded），探针却全失败：WaitSettled 必须恒定时间内返回。
	g.everDegraded.Store(true)
	maxWait := 10 * time.Second
	start := time.Now()
	ok := g.WaitSettled(context.Background(), maxWait)
	elapsed := time.Since(start)
	if ok {
		t.Fatal("本轮探针全失败且 everOK 已复位时 WaitSettled 应返回 false")
	}
	if elapsed >= 5*time.Second {
		t.Fatalf("跨轮 WaitSettled 未在恒定时间内返回，耗时 %v（maxWait=%v）", elapsed, maxWait)
	}
}

// 已进入拥塞等待分支后取消 ctx：WaitSettled 经 select(ctx.Done) 快返 false，
// 不拖尾到 maxWait。用真实可达探针（回环监听）保持轮询进入等待循环，
// everOK=true 避免走「探针不可用」立即返回分支，确保测的是 select 取消路径。
func TestNetGuardWaitSettledCancelledWhileWaitingFast(t *testing.T) {
	origTargets := ngProbeTargets
	origDial := ngDialContext
	g := &netGuard{}
	ctx, cancel := context.WithCancel(context.Background())
	// 先取消并等后台探针退出，再恢复包级注入点，否则与 probe 的快照读构成数据竞争。
	defer func() {
		cancel()
		waitGuardIdle(t, g)
		ngDialContext = origDial
		ngProbeTargets = origTargets
	}()

	// 探针调用计数：证明本用例真的进了等待循环（至少探测一轮），
	// 而不是在入口早退。否则删掉循环内的 ctx 判定仍可能绿。
	var probeCalls atomic.Int32
	ngDialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		probeCalls.Add(1)
		return origDial(ctx, network, addr)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skipf("本机无法监听探针端口: %v", err)
	}
	defer ln.Close()
	ngProbeTargets = []string{ln.Addr().String()}

	g.everOK.Store(true)
	g.everDegraded.Store(true)

	done := make(chan bool, 1)
	go func() { done <- g.WaitSettled(ctx, 15*time.Second) }()
	// 等 WaitSettled 进入等待循环（首轮 probe 成功只计 1 次 good，未满 2 次）后再取消。
	time.Sleep(200 * time.Millisecond)
	cancel()
	select {
	case ok := <-done:
		if ok {
			t.Fatal("取消后 WaitSettled 应返回 false")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("已取消 ctx 未贯通 WaitSettled select，等待未快返（疑似仍在等满 maxWait 或 500ms 轮询未收敛）")
	}
	if probeCalls.Load() < 1 {
		t.Fatal("探针从未被调用：用例未进入等待循环，删掉循环内 ctx 判定仍会绿")
	}
}

// 旧代迟到的 stopGen 不得清掉新一代的 running，也不关新一代闸门（generation 守卫）。
func TestNetGuardStopGenIgnoresStaleGeneration(t *testing.T) {
	g := &netGuard{}
	g.lifeMu.Lock()
	g.curGen = 1
	g.running.Store(true)
	g.lifeMu.Unlock()
	g.gates[GateAlive].reset(2, 1, 1)

	g.stopGen(1)
	if !g.gates[GateAlive].mu.TryLock() {
		t.Fatal("stopGen(1) 应能关闭本代闸门")
	}
	g.gates[GateAlive].mu.Unlock()

	// 新一代接管
	g.gates[GateAlive].reset(2, 1, 2)
	g.lifeMu.Lock()
	g.curGen = 2
	g.running.Store(true)
	g.lifeMu.Unlock()
	g.stopGen(1) // 旧代迟到停止
	if !g.running.Load() {
		t.Fatal("旧代 stopGen 不得清掉新一代的 running")
	}
	g.gates[GateAlive].mu.Lock()
	cap := g.gates[GateAlive].capacity
	g.gates[GateAlive].mu.Unlock()
	if cap == 0 {
		t.Fatal("旧代 stopGen 不得关闭新一代闸门")
	}
	g.stopGen(2)
}

// 未拥塞路径也不能忽略已取消的 ctx：旧实现直接返回 true。
func TestNetGuardWaitSettledUncongestedCanceledCtx(t *testing.T) {
	g := &netGuard{}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	if g.WaitSettled(ctx, 5*time.Second) {
		t.Fatal("已取消 ctx 在未拥塞路径也必须返回 false")
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("未拥塞取消路径应快速返回，耗时 %v", elapsed)
	}
}

// WaitSettled 的总时长必须受 maxWait 约束：probe 内部 5s 超时不得越过 maxWait，
// 且挂起中的 probe 在取消时应快速返回。用包级拨号钩子模拟黑洞目标。
func TestNetGuardWaitSettledBoundedByMaxWaitDuringProbe(t *testing.T) {
	origTargets, origDial := ngProbeTargets, ngDialContext
	defer func() {
		ngProbeTargets, ngDialContext = origTargets, origDial
	}()

	ngProbeTargets = []string{"192.0.2.1:81"}
	ngDialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}

	g := &netGuard{}
	g.everOK.Store(true)
	g.everDegraded.Store(true)

	start := time.Now()
	if g.WaitSettled(context.Background(), 150*time.Millisecond) {
		t.Fatal("探针挂起时 WaitSettled 超时应返回 false")
	}
	elapsed := time.Since(start)
	if elapsed > time.Second {
		t.Fatalf("WaitSettled 总时长应受 maxWait（150ms）约束，实际 %v（probe 可能吃满 5s）", elapsed)
	}
	if elapsed < 100*time.Millisecond {
		t.Fatalf("WaitSettled 过早返回 %v，未等到 maxWait", elapsed)
	}
	if g.everDegraded.Load() {
		t.Fatal("同代 WaitSettled 返回后应清理 everDegraded")
	}

	// 等待中被取消：挂起中的 probe 应随 ctx 立即结束，不拖满 maxWait 或 5s probe 超时。
	g.everDegraded.Store(true)
	cctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()
	start = time.Now()
	if g.WaitSettled(cctx, 5*time.Second) {
		t.Fatal("等待中被取消应返回 false")
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("取消未贯通挂起 probe，耗时 %v", elapsed)
	}
}

// 旧代的 probe/收紧/恢复必须被丢弃，不得污染新一代状态。
func TestNetGuardStaleGenerationDiscarded(t *testing.T) {
	origTargets, origDial := ngProbeTargets, ngDialContext
	defer func() {
		ngProbeTargets, ngDialContext = origTargets, origDial
	}()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skipf("本机无法监听探针端口: %v", err)
	}
	defer ln.Close()
	ngProbeTargets = []string{ln.Addr().String()}

	g := &netGuard{}
	const staleGen, curGen = 1, 2
	g.lifeMu.Lock()
	g.curGen = curGen
	g.running.Store(true)
	g.lifeMu.Unlock()
	g.gates[GateMedia].reset(12, 4, curGen)

	// 旧代操作全部丢弃
	if !g.probe(context.Background(), staleGen) {
		t.Fatal("预置：探针应能连通回环监听")
	}
	if g.everOK.Load() {
		t.Fatal("旧代 probe 不得写入 everOK")
	}
	if g.recordDegraded(staleGen) {
		t.Fatal("旧代 recordDegraded 不应报告首次拥塞")
	}
	if g.degraded.Load() || g.everDegraded.Load() || g.shrinkCount.Load() != 0 {
		t.Fatal("旧代 recordDegraded 不得改拥塞标记/计数")
	}
	if g.shrinkAll(staleGen) || g.markDegraded(staleGen) || g.growAll(staleGen) {
		t.Fatal("旧代闸门/状态操作应被丢弃")
	}
	g.gates[GateMedia].mu.Lock()
	limit := g.gates[GateMedia].limit
	g.gates[GateMedia].mu.Unlock()
	if limit != 12 {
		t.Fatalf("旧代操作不得改闸门上限，limit=%d 期望 12", limit)
	}

	// 当前代正常生效
	if !g.probe(context.Background(), curGen) {
		t.Fatal("当前代 probe 应连通")
	}
	if !g.everOK.Load() {
		t.Fatal("当前代 probe 应写入 everOK")
	}
	if !g.recordDegraded(curGen) {
		t.Fatal("当前代首次拥塞应返回 true")
	}
	if !g.degraded.Load() || !g.everDegraded.Load() || g.shrinkCount.Load() != 1 {
		t.Fatal("当前代 recordDegraded 应写拥塞标记与计数")
	}
	g.gates[GateMedia].mu.Lock()
	limit = g.gates[GateMedia].limit
	g.gates[GateMedia].mu.Unlock()
	if limit >= 12 {
		t.Fatalf("当前代应收紧闸门上限，limit=%d", limit)
	}
	if !g.recordRecovered(curGen) {
		t.Fatal("当前代恢复应返回 true")
	}
	if g.degraded.Load() {
		t.Fatal("当前代恢复后不应仍为拥塞")
	}
	g.gates[GateMedia].mu.Lock()
	grown := g.gates[GateMedia].limit
	g.gates[GateMedia].mu.Unlock()
	if grown <= limit {
		t.Fatalf("当前代恢复应加回闸门上限，%d -> %d", limit, grown)
	}

	// 当前代再次拥塞后，旧代恢复不得清除它
	if !g.recordDegraded(curGen) {
		t.Fatal("当前代再次拥塞应返回 true")
	}
	if g.recordRecovered(staleGen) {
		t.Fatal("旧代 recordRecovered 应被丢弃")
	}
	if !g.degraded.Load() {
		t.Fatal("旧代恢复不得清除当前代拥塞标记")
	}
	if !g.markRecovered(curGen) || g.degraded.Load() {
		t.Fatal("当前代 markRecovered 应生效")
	}
}

// Start 必须在 lifeMu 内复位共享状态与闸门，最后再置 running。
func TestNetGuardStartResetsStateAndGates(t *testing.T) {
	origTargets, origDial := ngProbeTargets, ngDialContext
	defer func() {
		ngProbeTargets, ngDialContext = origTargets, origDial
	}()

	ngProbeTargets = []string{"192.0.2.1:81"}
	ngDialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}

	g := &netGuard{}
	g.degraded.Store(true)
	g.everOK.Store(true)
	g.everDegraded.Store(true)
	g.shrinkCount.Store(7)
	g.degradedNanos.Store(99)
	g.gates[GateMedia].reset(1, 1, 99)

	ctx, cancel := context.WithCancel(context.Background())
	g.Start(ctx, GateCaps{Media: 12}, 5)
	if !g.running.Load() {
		t.Fatal("Start 返回时 running 应为 true")
	}
	if g.degraded.Load() || g.everOK.Load() || g.everDegraded.Load() ||
		g.shrinkCount.Load() != 0 || g.degradedNanos.Load() != 0 || g.recheckLeft.Load() != 5 {
		t.Fatal("Start 未完整复位本轮共享状态")
	}
	g.lifeMu.Lock()
	curGen := g.curGen
	g.lifeMu.Unlock()
	g.gates[GateMedia].mu.Lock()
	gateGen, cap, limit := g.gates[GateMedia].gen, g.gates[GateMedia].capacity, g.gates[GateMedia].limit
	g.gates[GateMedia].mu.Unlock()
	if gateGen != curGen || cap != 12 || limit != 12 {
		t.Fatalf("Start 未按新代重置闸门：gen=%d curGen=%d cap=%d limit=%d", gateGen, curGen, cap, limit)
	}

	cancel()
	deadline := time.Now().Add(time.Second)
	for g.running.Load() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if g.running.Load() {
		t.Fatal("ctx 取消后后台探针未退出")
	}
}

// WaitSettled 的 everDegraded 清理必须限定在调用时所属代际：
// 旧轮退出时不得抹掉新一轮已置位的拥塞标记。
func TestNetGuardWaitSettledCleanupRespectsGeneration(t *testing.T) {
	origTargets, origDial := ngProbeTargets, ngDialContext
	defer func() {
		ngProbeTargets, ngDialContext = origTargets, origDial
	}()

	ngProbeTargets = []string{"192.0.2.1:81"}
	entered := make(chan struct{}, 1)
	ngDialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-ctx.Done()
		return nil, ctx.Err()
	}

	g := &netGuard{}
	g.lifeMu.Lock()
	g.curGen = 1
	g.lifeMu.Unlock()
	g.everDegraded.Store(true)
	g.everOK.Store(true)

	oldCtx, oldCancel := context.WithCancel(context.Background())
	done := make(chan bool, 1)
	go func() { done <- g.WaitSettled(oldCtx, 15*time.Second) }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("WaitSettled 未进入 probe")
	}

	// 新一轮 Start 递增代际并复位共享状态
	newCtx, newCancel := context.WithCancel(context.Background())
	g.Start(newCtx, GateCaps{Media: 1}, 0)
	// 模拟新一轮检测已触发拥塞
	g.everDegraded.Store(true)

	oldCancel()
	select {
	case ok := <-done:
		if ok {
			t.Fatal("旧轮取消应返回 false")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("旧轮 WaitSettled 取消未快返")
	}
	if !g.everDegraded.Load() {
		t.Fatal("旧代 WaitSettled 清理不得清除新一代的 everDegraded")
	}

	newCancel()
	deadline := time.Now().Add(time.Second)
	for g.running.Load() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
}

// waitGateCond 轮询闸门内部状态直到条件成立，避免用固定睡眠猜时序。
func waitGateCond(t *testing.T, g *gate, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		g.mu.Lock()
		ok := cond()
		g.mu.Unlock()
		if ok {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("等待闸门状态超时")
}

// 换代后旧等待者即使 ctx 永不取消也必须退出：
// reset 关闭旧等待信号，acquire 按入队代际判定为「未获证」。
func TestNetGuardAcquireStaleWaiterExitsOnNewGeneration(t *testing.T) {
	g := &gate{}
	g.reset(1, 1, 1)
	if !g.acquire(context.Background()) {
		t.Fatal("旧代持有者应获许可")
	}
	blocked := make(chan bool, 1)
	go func() { blocked <- g.acquire(context.Background()) }()
	waitGateCond(t, g, func() bool { return len(g.waiters) == 1 })

	g.reset(1, 1, 2) // 新代接管，旧等待队列整体作废
	select {
	case ok := <-blocked:
		if ok {
			t.Fatal("换代后旧等待者不得获证")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("永不取消的旧等待者在换代后未退出")
	}
}

// 时序回归：旧代 waiter 挂起 → 新代接管 → 取消旧 ctx。
// 旧代的取消路径不得扣新代 inflight，也不得放行新代等待者。
func TestNetGuardStaleWaiterCancelDoesNotGrantNewGen(t *testing.T) {
	g := &gate{}
	g.reset(1, 1, 1)
	if !g.acquire(context.Background()) {
		t.Fatal("旧代持有者应获许可")
	}
	oldCtx, oldCancel := context.WithCancel(context.Background())
	oldDone := make(chan bool, 1)
	go func() { oldDone <- g.acquire(oldCtx) }()
	waitGateCond(t, g, func() bool { return len(g.waiters) == 1 })

	g.reset(1, 1, 2) // 新代接管
	if !g.acquire(context.Background()) {
		t.Fatal("新代持有者应获许可")
	}
	newCtx, newCancel := context.WithCancel(context.Background())
	defer newCancel()
	newDone := make(chan bool, 1)
	go func() { newDone <- g.acquire(newCtx) }()
	waitGateCond(t, g, func() bool { return len(g.waiters) == 1 })

	oldCancel()
	select {
	case ok := <-oldDone:
		if ok {
			t.Fatal("旧代取消等待者不得获证")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("旧代等待者取消后未退出")
	}

	g.mu.Lock()
	inflight, waiters := g.inflight, len(g.waiters)
	g.mu.Unlock()
	if inflight != 1 || waiters != 1 {
		t.Fatalf("旧代取消污染新代：inflight=%d（期望 1）waiters=%d（期望 1）", inflight, waiters)
	}
	select {
	case ok := <-newDone:
		t.Fatalf("新代等待者不应被旧代取消放行，got %v", ok)
	default:
	}

	// 旧代与新代持有者各归还一次（release 无代际令牌，先冲销 stale），
	// 之后新代等待者应正常获证。
	g.release() // 旧代持有者
	g.release() // 新代持有者
	select {
	case ok := <-newDone:
		if !ok {
			t.Fatal("新代释放后等待者应获证")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("新代等待者未获证")
	}
	g.release() // 新代等待者获证后的许可
}

// 时序回归：旧代获证 → Start 新代 → 旧代 release。
// 旧代归还不得扣新代 inflight，也不得放行新代等待者；后续 acquire 限额仍正确。
func TestNetGuardReleaseStaleGenerationDoesNotDecrementNewGen(t *testing.T) {
	g := &gate{}
	g.reset(1, 1, 1)
	if !g.acquire(context.Background()) {
		t.Fatal("旧代持有者应获许可")
	}

	g.reset(1, 1, 2) // Start 新代接管
	if !g.acquire(context.Background()) {
		t.Fatal("新代持有者应获许可")
	}

	g.release() // 旧代归还：应只冲销 stale
	g.mu.Lock()
	inflight, stale := g.inflight, g.stale
	g.mu.Unlock()
	if inflight != 1 || stale != 0 {
		t.Fatalf("旧代归还不应扣新代 inflight：inflight=%d（期望 1）stale=%d（期望 0）", inflight, stale)
	}

	// 限额仍为 1：新代第二次 acquire 必须排队超时，不得被超额放行。
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if g.acquire(ctx) {
		t.Fatal("旧代归还后新代出现超额放行（inflight 被误扣）")
	}

	// 新代持有者释放后，空位应正常可用。
	g.release()
	if !g.acquire(context.Background()) {
		t.Fatal("新代持有者释放后应能再次获许可")
	}
	g.release()
}

// 时序回归：旧代获证 → close 旧代 → 新代 reset 并占满 + 排队 → 旧代 release。
// close 必须把 inflight 转入 stale：旧代归还不能扣新代 inflight，
// 也不能放行新代等待者。
func TestNetGuardCloseCarriesInflightToStale(t *testing.T) {
	g := &gate{}
	g.reset(1, 1, 1)
	if !g.acquire(context.Background()) {
		t.Fatal("旧代持有者应获许可")
	}
	g.close(1) // 旧代闸门关闭：inflight 必须转入 stale

	g.reset(1, 1, 2) // 新代接管
	if !g.acquire(context.Background()) {
		t.Fatal("新代持有者应获许可")
	}
	waitCtx, waitCancel := context.WithCancel(context.Background())
	defer waitCancel()
	waiterDone := make(chan bool, 1)
	go func() { waiterDone <- g.acquire(waitCtx) }()
	waitGateCond(t, g, func() bool { return len(g.waiters) == 1 })

	g.release() // 旧代归还：只冲销 stale

	g.mu.Lock()
	inflight, stale, waiters := g.inflight, g.stale, len(g.waiters)
	g.mu.Unlock()
	if inflight != 1 || stale != 0 || waiters != 1 {
		t.Fatalf("旧代归还应只冲销 stale：inflight=%d（期望 1）stale=%d（期望 0）waiters=%d（期望 1）", inflight, stale, waiters)
	}
	select {
	case ok := <-waiterDone:
		t.Fatalf("旧代归还不应放行新代等待者，got %v", ok)
	default:
	}

	// 新代持有者释放后，等待者应正常获证。
	g.release()
	select {
	case ok := <-waiterDone:
		if !ok {
			t.Fatal("新代释放后等待者应获证")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("新代等待者未获证")
	}
	g.release() // 等待者持有的许可
}

// 组间切换时序：上一组 probeCancel 之后后台 stopGen 是异步的（这里用钩子卡住它），
// 新一组 Start 必须同步结束旧代并重新限容，不能因 running=true 提前返回；
// 否则旧 stopGen 稍后会按同一代把新代闸门关成 capacity=0，全部直通。
func TestNetGuardStartEndsLateStopGen(t *testing.T) {
	origTargets, origDial := ngProbeTargets, ngDialContext
	defer func() { ngProbeTargets, ngDialContext = origTargets, origDial }()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skipf("本机无法监听探针端口: %v", err)
	}
	defer ln.Close()
	ngProbeTargets = []string{ln.Addr().String()}

	g := &netGuard{}
	ctx1, cancel1 := context.WithCancel(context.Background())
	g.Start(ctx1, GateCaps{Media: 1}, 0)
	g.lifeMu.Lock()
	gen1 := g.curGen
	g.lifeMu.Unlock()

	// 卡住旧代后台 stopGen，复现「probeCancel 之后它还活着」的窗口。
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	g.stopHook = func(gen uint64) {
		if gen != gen1 {
			return
		}
		once.Do(func() {
			close(entered)
			<-release
		})
	}
	cancel1()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("旧代 stopGen 未进入阻塞钩子")
	}

	// 新一组启动：必须换新代并重新限容。
	ctx2, cancel2 := context.WithCancel(context.Background())
	g.Start(ctx2, GateCaps{Media: 1}, 0)

	g.gates[GateMedia].mu.Lock()
	gen2, cap2 := g.gates[GateMedia].gen, g.gates[GateMedia].capacity
	g.gates[GateMedia].mu.Unlock()
	if gen2 == gen1 || cap2 != 1 {
		t.Fatalf("Start 未同步开启新代：gen=%d（旧 %d）capacity=%d（期望 1）", gen2, gen1, cap2)
	}

	// 同步复跑一次迟到的旧代停止：代际已变，必须空转。
	close(release)
	g.stopGen(gen1)
	g.gates[GateMedia].mu.Lock()
	capAfter := g.gates[GateMedia].capacity
	g.gates[GateMedia].mu.Unlock()
	if capAfter != 1 {
		t.Fatalf("迟到 stopGen 关闭了新代闸门：capacity=%d（期望 1）", capAfter)
	}

	// 行为断言：新代仍限容，第二个 Acquire 必须排队超时。
	if !g.Acquire(context.Background(), GateMedia) {
		t.Fatal("新代应能获证")
	}
	short, cancelShort := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancelShort()
	if g.Acquire(short, GateMedia) {
		t.Fatal("新代闸门未限容：旧代 stopGen 之后 Acquire 直通")
	}
	g.Release(GateMedia)

	// 收尾：等两代后台探针退出。
	cancel2()
	deadline := time.Now().Add(2 * time.Second)
	for g.running.Load() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
}
