package utils

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// 本机网络健康探针 + 自适应并发闸门（拥塞保护）
//
// 背景：检测时会同时打开大量到代理服务器的连接，家用路由器的 NAT/conntrack 连接表、
// DNS、上下行队列可能被打满，表现为「本来存活的节点」也大面积超时，
// 检测结束后紧接着的通知请求也会超时。
const (
	ngProbeTimeout  = 5 * time.Second // 单次探测超时
	ngProbeInterval = 3 * time.Second // 探测间隔
	ngShrinkAfter   = 3               // 连续多少次「全部探测目标都失败」才判定拥塞（约 3~6 秒）
	ngRecoverAfter  = 3               // 连续多少次探测成功才开始加回并发
	ngMinFloor      = 8               // 测活闸门收紧时并发下限的绝对最小值（容量更小时取容量）
)

// GateKind 流水线阶段闸门类型。
type GateKind int

const (
	GateAlive GateKind = iota // 测活：同时在途的测活数
	GateSpeed                 // 测速：同时在途的下载测速数（占带宽最多）
	GateMedia                 // 媒体检测：同时在途的「单平台检测任务」数（每个节点会并发多个平台）
	gateCount
)

// 各闸门收紧时的并发下限（与容量 1/2 取较大值，且不超过容量）。
var gateMinFloor = [gateCount]int{GateAlive: ngMinFloor, GateSpeed: 2, GateMedia: 4}

// GateCaps 各闸门容量，0 表示该阶段不设闸门。
type GateCaps struct{ Alive, Speed, Media int }

// ngProbeTargets 探测目标：只要「本机网络是通的」即可，所以不必是境外站点。
// 同时覆盖国内 DNS（阿里 / 腾讯 / 114）以及微软、苹果的连通性检测地址，
// 任意一个 TCP 握手成功即视为本机网络正常（握手后立即关闭，不产生实际流量）。
// 全部使用 IP，避免把本机 DNS 解析的波动混进来；个别 IP 日后失效也无妨，因为只需任意一个连通。
var ngProbeTargets = []string{
	"223.5.5.5:53",       // 阿里 DNS
	"119.29.29.29:53",    // 腾讯 DNSPod
	"114.114.114.114:53", // 114 DNS
	"1.1.8.8:53",
}

// ngDialContext 抽成包级变量便于测试模拟黑洞/挂起拨号；生产路径走标准 Dialer。
var ngDialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, network, addr)
}

type netGuard struct {
	running      atomic.Bool // 后台探针是否在运行
	degraded     atomic.Bool // 当前是否判定为拥塞
	everOK       atomic.Bool // 是否探测成功过（用于识别「探针目标在本环境不可用」）
	everDegraded atomic.Bool // 本次检测中是否出现过拥塞（决定收尾 / 通知前是否需要等待）
	recheckLeft  atomic.Int64

	// lifeMu 串行 Start 与 stopGen 的代际切换：curGen 只在锁内读写，
	// running 与代际同步置位，避免旧 goroutine 的迟到 stop 关掉新一轮状态。
	lifeMu sync.Mutex
	curGen uint64
	// stopHook 仅供测试注入（生产恒为 nil）：stopGen 在动状态前调用它，
	// 用于复现「旧代 stopGen 迟到」的时序。
	stopHook func(gen uint64)

	// 统计：用于检测结束后输出一行摘要，便于判断保护机制是否介入、介入了多久
	shrinkCount   atomic.Int64
	degradedNanos atomic.Int64
	degradedSince atomic.Int64 // 本轮拥塞开始的 UnixNano，0 表示当前未拥塞

	gates [gateCount]gate // 各阶段自适应闸门
}

// NetGuard 全局本机网络健康探针
var NetGuard = &netGuard{}

// probe 并发探测所有目标，任意一个连通即返回 true。
// 只有 gen 仍为当前代时才记录 everOK，旧代迟到结果直接丢弃。
func (g *netGuard) probe(ctx context.Context, gen uint64) bool {
	pctx, cancel := context.WithTimeout(ctx, ngProbeTimeout)
	defer cancel()

	// 快照包级可替换点再启动 goroutine：测试在用例结束时恢复
	// ngDialContext / ngProbeTargets，而这里的探测 goroutine 可能活得更久，
	// 直接读包级变量会与恢复操作构成数据竞争（-race 实测）。
	dial := ngDialContext
	targets := ngProbeTargets

	ch := make(chan bool, len(targets)) // 带缓冲，提前返回时其余 goroutine 不会阻塞泄漏
	for _, addr := range targets {
		go func(addr string) {
			conn, err := dial(pctx, "tcp", addr)
			if err != nil {
				ch <- false
				return
			}
			_ = conn.Close()
			ch <- true
		}(addr)
	}

	for range targets {
		select {
		case ok := <-ch:
			if ok {
				g.runForGen(gen, func() { g.everOK.Store(true) })
				return true
			}
		case <-pctx.Done():
			return false
		}
	}
	return false
}

// runForGen 在 lifeMu 保护下仅对当前代执行状态变更；代际已切换则丢弃。
func (g *netGuard) runForGen(gen uint64, fn func()) bool {
	g.lifeMu.Lock()
	defer g.lifeMu.Unlock()
	if g.curGen != gen {
		return false
	}
	fn()
	return true
}

// isActiveGen 判断 gen 是否仍是正在运行的那一代。
func (g *netGuard) isActiveGen(gen uint64) bool {
	g.lifeMu.Lock()
	defer g.lifeMu.Unlock()
	return g.curGen == gen && g.running.Load()
}

// gate 单个阶段的自适应并发闸门（FIFO 等待队列）。
type gate struct {
	mu       sync.Mutex
	gen      uint64 // 所属启动代际；close 只关本代，防旧 goroutine 误关新一轮闸门
	capacity int    // 配置的最大在途数，0 表示不限制（闸门关闭）
	limit    int    // 当前允许的在途数，capacity 以内浮动
	minFloor int
	inflight int
	// stale 旧代尚未归还的许可数。reset 把 inflight 转入这里：旧代闸门已作废，
	// 旧持有者的 release 只冲销它，不扣新代 inflight，也不放行新代等待者。
	// release 没有代际令牌（NetGuard.Release 只收 GateKind），因此按计数冲销：
	// 旧代许可必然先于新代获证，任意一次 release 先核销旧代，聚合结果等价于
	// 「旧代归还直接丢弃」，代价是旧持有者未归还前新代空位可能延迟放行。
	stale   int
	waiters []chan struct{} // 被授予许可时 channel 被关闭
}

func (g *gate) reset(capacity, minFloor int, gen uint64) {
	g.mu.Lock()
	g.gen = gen
	g.capacity = max(capacity, 0)
	g.limit = g.capacity
	g.minFloor = minFloor
	// 旧代已获证的持有者仍可能晚些归还：把它们转入 stale，
	// 由 release 冲销，避免旧代 release 扣掉新代 inflight。
	g.stale += g.inflight
	g.inflight = 0
	// 旧代等待队列整体作废：关闭各自的信号通道唤醒等待者。
	// acquire 收到信号后会核对入队代际，旧代一律按「未获证」返回，
	// 既不扣新代 inflight，也不放行新代等待者。
	for _, ch := range g.waiters {
		close(ch)
	}
	g.waiters = nil
	g.mu.Unlock()
}

// grantLocked 在有空位时按 FIFO 顺序放行等待者。调用时必须持有 mu。
func (g *gate) grantLocked() {
	for len(g.waiters) > 0 && g.inflight < g.limit {
		ch := g.waiters[0]
		g.waiters = g.waiters[1:]
		g.inflight++
		close(ch)
	}
}

// acquire 获取一个在途许可。闸门关闭、或在途数未达上限时立即返回 true。
// 返回 false 表示 ctx 已结束，此时没有占用许可，调用方不得调用 release。
func (g *gate) acquire(ctx context.Context) bool {
	g.mu.Lock()
	if g.capacity == 0 {
		g.mu.Unlock()
		return true
	}
	if g.inflight < g.limit && len(g.waiters) == 0 {
		g.inflight++
		g.mu.Unlock()
		return true
	}
	gen := g.gen
	ch := make(chan struct{})
	g.waiters = append(g.waiters, ch)
	g.mu.Unlock()

	select {
	case <-ch:
		// 信号可能来自「授予许可」或「换代作废」。旧代许可已随 reset 归零，
		// 不能再当作新代许可返回，否则调用方 release 会扣掉新代的在途数。
		g.mu.Lock()
		stale := g.gen != gen
		g.mu.Unlock()
		return !stale
	case <-ctx.Done():
		g.mu.Lock()
		// 换代后旧等待者一律直接退出：不碰新代 inflight，也不放行新代等待者。
		if g.gen != gen {
			g.mu.Unlock()
			return false
		}
		for i, w := range g.waiters {
			if w == ch {
				g.waiters = append(g.waiters[:i], g.waiters[i+1:]...)
				g.mu.Unlock()
				return false
			}
		}
		// 已经被授予许可（与 ctx 结束竞态）：归还后返回 false
		if g.inflight > 0 {
			g.inflight--
		}
		g.grantLocked()
		g.mu.Unlock()
		return false
	}
}

// release 归还一个在途许可。与成功的 acquire 一一对应。
func (g *gate) release() {
	g.mu.Lock()
	if g.stale > 0 {
		// 旧代许可归还：旧代闸门已随 reset 作废，只冲销 stale。
		// 不扣新代 inflight，也不 grantLocked（旧代许可不构成新代容量）。
		g.stale--
		g.mu.Unlock()
		return
	}
	if g.capacity != 0 {
		if g.inflight > 0 {
			g.inflight--
		}
		g.grantLocked()
	}
	g.mu.Unlock()
}

// shrink 拥塞：在途上限缩减 25%，不低于「容量的 1/2 与 minFloor 的较大值」（且不超过容量）。
// gen 不匹配（闸门已被新一轮接管）时丢弃。
func (g *gate) shrink(gen uint64) {
	g.mu.Lock()
	if g.gen == gen && g.capacity != 0 {
		floor := min(g.capacity, max(g.minFloor, g.capacity/2))
		g.limit = max(floor, g.limit*3/4)
	}
	g.mu.Unlock()
}

// grow 恢复：在途上限逐步加回，每次约 20% 容量。
// gen 不匹配（闸门已被新一轮接管）时丢弃。
func (g *gate) grow(gen uint64) {
	g.mu.Lock()
	if g.gen == gen && g.capacity != 0 && g.limit < g.capacity {
		g.limit = min(g.capacity, g.limit+max(1, g.capacity/5))
		g.grantLocked()
	}
	g.mu.Unlock()
}

// close 关闭闸门并放行所有等待者。
// gen 不匹配（闸门已被新一轮 Start 接管）时直接跳过：否则旧 goroutine 迟到的
// stop 会把新一轮刚 reset 好的闸门关掉，表现为新一轮检测无闸门保护。
func (g *gate) close(gen uint64) {
	g.mu.Lock()
	if g.gen != gen {
		g.mu.Unlock()
		return
	}
	// 旧代已获证的持有者仍可能晚些归还：转入 stale 由 release 冲销。
	// 否则下一轮 reset 后，迟到的 release 会扣掉新代 inflight 并放行新代等待者。
	g.stale += g.inflight
	g.capacity, g.limit, g.inflight = 0, 0, 0
	for _, ch := range g.waiters {
		close(ch)
	}
	g.waiters = nil
	g.mu.Unlock()
}

// Acquire 获取指定阶段的一个在途许可；未启用保护 / 网络健康时几乎立即返回 true。
// 返回 false 表示 ctx 已结束，此时没有占用许可，调用方不得调用 Release。
func (g *netGuard) Acquire(ctx context.Context, k GateKind) bool {
	return g.gates[k].acquire(ctx)
}

// Release 归还指定阶段的一个在途许可，与成功的 Acquire 一一对应。
func (g *netGuard) Release(k GateKind) { g.gates[k].release() }

// shrinkAll 所有阶段同比例收紧；代际不匹配则丢弃。
func (g *netGuard) shrinkAll(gen uint64) bool {
	return g.runForGen(gen, func() {
		for i := range g.gates {
			g.gates[i].shrink(gen)
		}
	})
}

// growAll 所有阶段同步加回；代际不匹配则丢弃。
func (g *netGuard) growAll(gen uint64) bool {
	return g.runForGen(gen, func() {
		for i := range g.gates {
			g.gates[i].grow(gen)
		}
	})
}

// endGenLocked 在持有 lifeMu 时结束 gen 代：清运行标记并累计拥塞时长。
// 返回 false 表示该代已被新一轮取代，不得再动其闸门。
func (g *netGuard) endGenLocked(gen uint64) bool {
	if g.curGen != gen {
		return false
	}
	g.running.Store(false)
	g.markRecoveredLocked()
	return true
}

// stopGen 停止 gen 代的保护：只关本代闸门并清本代运行标记。
// 若代际已被新一轮 Start 取代（curGen 已递增），直接返回，不动新一轮状态。
func (g *netGuard) stopGen(gen uint64) {
	if g.stopHook != nil {
		g.stopHook(gen)
	}
	g.lifeMu.Lock()
	ended := g.endGenLocked(gen)
	g.lifeMu.Unlock()
	if !ended {
		return
	}
	for i := range g.gates {
		g.gates[i].close(gen)
	}
}

// stop 停止当前代保护（无代际参数的兼容入口）。
func (g *netGuard) stop() {
	g.lifeMu.Lock()
	gen := g.curGen
	g.lifeMu.Unlock()
	g.stopGen(gen)
}

// markDegradedLocked 进入拥塞状态（幂等），调用方须持 lifeMu。返回是否为本轮首次进入。
func (g *netGuard) markDegradedLocked() bool {
	if g.degraded.CompareAndSwap(false, true) {
		g.degradedSince.Store(time.Now().UnixNano())
		return true
	}
	return false
}

// markDegraded 进入拥塞状态（幂等）；代际不匹配则丢弃。返回是否为本轮首次进入。
func (g *netGuard) markDegraded(gen uint64) bool {
	first := false
	if !g.runForGen(gen, func() { first = g.markDegradedLocked() }) {
		return false
	}
	return first
}

// markRecoveredLocked 退出拥塞状态（幂等），并累计拥塞时长，调用方须持 lifeMu。
func (g *netGuard) markRecoveredLocked() bool {
	if g.degraded.CompareAndSwap(true, false) {
		if since := g.degradedSince.Swap(0); since > 0 {
			g.degradedNanos.Add(time.Now().UnixNano() - since)
		}
		return true
	}
	return false
}

// markRecovered 退出拥塞状态（幂等）；代际不匹配则丢弃。
func (g *netGuard) markRecovered(gen uint64) bool {
	recovered := false
	if !g.runForGen(gen, func() { recovered = g.markRecoveredLocked() }) {
		return false
	}
	return recovered
}

// recordDegraded 在当前代记录一次拥塞收紧（标记+计数+闸门收紧+首次进入判定）；
// 代际不匹配则整组丢弃。返回是否本轮首次进入拥塞。
func (g *netGuard) recordDegraded(gen uint64) bool {
	first := false
	if !g.runForGen(gen, func() {
		g.everDegraded.Store(true)
		g.shrinkCount.Add(1)
		for i := range g.gates {
			g.gates[i].shrink(gen)
		}
		first = g.markDegradedLocked()
	}) {
		return false
	}
	return first
}

// recordRecovered 在当前代记录一次恢复（退出拥塞+闸门加回）；代际不匹配则丢弃。
// 返回是否从拥塞状态首次恢复。
func (g *netGuard) recordRecovered(gen uint64) bool {
	recovered := false
	if !g.runForGen(gen, func() {
		recovered = g.markRecoveredLocked()
		for i := range g.gates {
			g.gates[i].grow(gen)
		}
	}) {
		return false
	}
	return recovered
}

// Start 启动后台探针与闸门，ctx 结束后自动停止。
//
//	caps          各阶段闸门容量，即配置的最大同时在途数（<=0 则该阶段不设闸门）
//	recheckBudget 拥塞期间允许复核的失败节点总数
//
// 本函数不阻塞。若启动阶段所有探测都失败，说明探针目标在当前环境不可用，自动关闭保护（不影响检测）。
func (g *netGuard) Start(ctx context.Context, caps GateCaps, recheckBudget int) {
	g.lifeMu.Lock()
	if g.running.Load() {
		// 上一组只做了 probeCancel：后台探针的 deferred stopGen 是异步的，
		// 此刻 running 仍可能为真。旧实现直接返回，curGen 不变，迟到的
		// stopGen 会按同一代关闭闸门（capacity=0），下一组 Acquire 全部直通、
		// shrink/grow 也因容量 0 失效。这里同步结束旧代再开新代，
		// 旧 stopGen 之后会因代际不匹配而空转。
		old := g.curGen
		g.endGenLocked(old)
		g.lifeMu.Unlock()
		for i := range g.gates {
			g.gates[i].close(old)
		}
		g.lifeMu.Lock()
	}
	g.curGen++
	myGen := g.curGen

	g.degraded.Store(false)
	g.degradedSince.Store(0)
	// everOK 必须每轮复位：它是「本轮探针目标可用」的证据，沿用上轮成功会让
	// WaitSettled 在本轮探针全失败时误判目标可用，白等满整个 maxWait 才返回。
	g.everOK.Store(false)
	g.everDegraded.Store(false)
	g.shrinkCount.Store(0)
	g.degradedNanos.Store(0)
	g.recheckLeft.Store(int64(max(recheckBudget, 0)))

	g.gates[GateAlive].reset(caps.Alive, gateMinFloor[GateAlive], myGen)
	g.gates[GateSpeed].reset(caps.Speed, gateMinFloor[GateSpeed], myGen)
	g.gates[GateMedia].reset(caps.Media, gateMinFloor[GateMedia], myGen)
	// 所有复位完成后再置 running：观察者看到 running=true 即代表本轮状态完整可用
	g.running.Store(true)
	g.lifeMu.Unlock()

	go func() {
		defer g.stopGen(myGen)

		// 启动校验：能连通至少一次，才说明探针目标在本环境可用，否则关闭保护。
		okOnce := false
		for range 3 {
			if !g.isActiveGen(myGen) {
				return
			}
			if g.probe(ctx, myGen) {
				okOnce = true
				break
			}
			if ctx.Err() != nil {
				return
			}
		}
		if !g.isActiveGen(myGen) {
			return
		}
		if !okOnce {
			slog.Debug("本机网络探针不可用，已禁用拥塞保护")
			return
		}

		ticker := time.NewTicker(ngProbeInterval)
		defer ticker.Stop()

		warned := false
		bad, good := 0, 0
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}

			if !g.isActiveGen(myGen) {
				return
			}
			ok := g.probe(ctx, myGen)
			if ctx.Err() != nil {
				return
			}
			if !g.isActiveGen(myGen) {
				return
			}

			if ok {
				bad = 0
				good++
				if good >= ngRecoverAfter {
					recovered := g.recordRecovered(myGen)
					if !g.isActiveGen(myGen) {
						return
					}
					if recovered {
						slog.Debug("本机网络已恢复，逐步恢复并发")
					}
				}
				continue
			}

			good = 0
			bad++
			// 所有探测目标连续 ngShrinkAfter 次都连不上，才认为本机网络被打满；之后每连续 ngShrinkAfter 次再收紧一档
			if bad >= ngShrinkAfter {
				bad = 0
				first := g.recordDegraded(myGen)
				if !g.isActiveGen(myGen) {
					return
				}
				if first {
					if !warned {
						warned = true
						slog.Warn("检测到网络拥塞，建议调整并发和宽带限制，程序已暂时调整检测参数")
					} else {
						slog.Debug("检测到本机网络再次拥塞，已收紧并发")
					}
				}
			}
		}
	}()
}

// Degraded 当前是否处于拥塞状态。
func (g *netGuard) Degraded() bool {
	return g.running.Load() && g.degraded.Load()
}

// TakeRecheck 拥塞期间领取一次失败复核名额。非拥塞或预算用尽返回 false。
// 预算有限是为了避免「所有死节点都复核一遍」把检测时间翻倍。
func (g *netGuard) TakeRecheck() bool {
	if !g.Degraded() {
		return false
	}
	return g.recheckLeft.Add(-1) >= 0
}

// Summary 返回本次检测的保护机制摘要；探针从未启动或从未介入时 intervened 为 false。
func (g *netGuard) Summary() (text string, intervened bool) {
	n := g.shrinkCount.Load()
	if n == 0 {
		return "", false
	}
	d := time.Duration(g.degradedNanos.Load())
	if since := g.degradedSince.Load(); since > 0 {
		d += time.Since(time.Unix(0, since))
	}
	return fmt.Sprintf("拥塞保护介入 %d 次，累计受限 %s", n, d.Round(time.Second)), true
}

// WaitSettled 主动探测直到本机网络连续 2 次正常，用于检测结束后、发送通知前。
// 仅当本次检测中出现过拥塞才会等待，否则立即返回；最多等待 maxWait。
func (g *netGuard) WaitSettled(ctx context.Context, maxWait time.Duration) bool {
	g.lifeMu.Lock()
	gen := g.curGen
	if ctx.Err() != nil {
		// 取消路径：清理本轮标记（按当前代）并立即返回 false
		g.everDegraded.Store(false)
		g.lifeMu.Unlock()
		return false
	}
	degraded := g.everDegraded.Load()
	g.lifeMu.Unlock()
	if !degraded {
		return true
	}
	// 无论成功、超时还是取消，都清除标记，避免后续无关的通知重复等待；
	// 仅当代际未变时清理，防止旧轮的清理抹掉新一轮已置位的拥塞标记。
	defer func() {
		g.lifeMu.Lock()
		if g.curGen == gen {
			g.everDegraded.Store(false)
		}
		g.lifeMu.Unlock()
	}()

	if maxWait < 0 {
		maxWait = 0
	}
	// 整体等待上限 ctx：probe 内部再衍生 5s 超时，实际取 min(5s, 剩余时间)，
	// 保证单轮 probe 与 500ms 轮询都不会越过 maxWait；取消会立即贯通拨号。
	waitCtx, cancel := context.WithTimeout(ctx, maxWait)
	defer cancel()

	good, announced := 0, false
	for {
		if ctx.Err() != nil {
			return false
		}
		if waitCtx.Err() != nil {
			slog.Warn("等待本机网络恢复超时，强制继续执行")
			return false
		}
		if g.probe(waitCtx, gen) {
			good++
			if good >= 2 {
				if announced {
					slog.Info("本机网络已完全恢复，即将完成任务")
				}
				return true
			}
		} else {
			good = 0
			if !g.everOK.Load() {
				return false // 探针在本环境不可用
			}
			if !announced {
				slog.Info("检测任务已完成，正在等待本机网络从拥塞中恢复...")
				announced = true
			}
		}
		if waitCtx.Err() != nil {
			if ctx.Err() != nil {
				return false
			}
			slog.Warn("等待本机网络恢复超时，强制继续执行")
			return false
		}
		select {
		case <-waitCtx.Done():
			if ctx.Err() != nil {
				return false
			}
			slog.Warn("等待本机网络恢复超时，强制继续执行")
			return false
		case <-time.After(500 * time.Millisecond):
		}
	}
}
