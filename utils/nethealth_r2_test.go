package utils

import (
	"context"
	"net"
	"testing"
	"time"
)

// 跨轮语义：上轮探测成功过（everOK=true），新一轮 Start 复位 everOK=false 后，
// 若本轮探针全失败，WaitSettled 应在首轮失败后按「探针不可用」立即返回，
// 而不是沿用上轮成功标记白等满整个 maxWait。
// 探针目标指向已关闭监听的回环端口，恒定连不上，不依赖外网。
func TestNetGuardWaitSettledAcrossRounds(t *testing.T) {
	origTargets := ngProbeTargets
	defer func() { ngProbeTargets = origTargets }()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skipf("本机无法监听探针端口: %v", err)
	}
	closedAddr := ln.Addr().String()
	_ = ln.Close() // 关闭后该端口恒定 refused，探针必全失败
	ngProbeTargets = []string{closedAddr}

	g := &netGuard{}
	g.everOK.Store(true) // 上轮探测成功过的残留状态

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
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
	defer func() { ngProbeTargets = origTargets }()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skipf("本机无法监听探针端口: %v", err)
	}
	defer ln.Close()
	ngProbeTargets = []string{ln.Addr().String()}

	g := &netGuard{}
	g.everOK.Store(true)
	g.everDegraded.Store(true)

	ctx, cancel := context.WithCancel(context.Background())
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
