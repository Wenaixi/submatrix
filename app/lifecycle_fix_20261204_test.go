package app

// 本文件锁定 FIX-07（app 生命周期）中 done/ticker 的并发安全。
//
// 背景：setTimer 与 Shutdown 都会关闭 app.done，而 Shutdown 原先的写法是
// 无锁的 `select` 判空 + `close`，既不与 setTimer 互斥、判空与关闭之间还是 TOCTOU。
// 于是「关闭时正好发生配置热重载」= 双 close → panic: close of closed channel，
// 且这是进程退出路径，无法 recover。
//
// 修法：两处共用 stopTimerLocked（在 timerMu 内完成「判空 + 关闭 + 置 nil + Stop」）。

import (
	"sync"
	"testing"
	"time"
)

func newTimerApp(t *testing.T) *App {
	t.Helper()
	return &App{done: make(chan struct{})}
}

// 并发反复调用 stopTimerLocked 不能 panic，且最终 done 为 nil。
//
// 变异验证：把 stopTimerLocked 改回「无锁 select + close」，本测试会报
// panic: close of closed channel（或 race detector 报警）。
func TestStopTimerLockedConcurrentNoDoubleClose(t *testing.T) {
	app := newTimerApp(t)

	var wg sync.WaitGroup
	// 32 个 goroutine 同时抢着关同一个 done。修复前必然有多个通过 select 的
	// default 分支，触发双 close。
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			app.stopTimerLocked()
		}()
	}
	wg.Wait()

	// 全部结束后必须已关闭且置 nil（nil 是「已关闭」的标记）
	app.timerMu.Lock()
	defer app.timerMu.Unlock()
	if app.done != nil {
		t.Fatal("并发停止后 done 应为 nil（表示已关闭）")
	}
}

// 并发「停止 + 重建」的交错：只要两者都走 timerMu，就不该 panic。
// 这模拟热重载（setTimer 重建）与退出（stopTimerLocked）同时发生。
func TestStopTimerLockedWithConcurrentRebuild(t *testing.T) {
	app := newTimerApp(t)

	var wg sync.WaitGroup
	// 一侧反复 stop
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			app.stopTimerLocked()
			time.Sleep(time.Microsecond)
		}
	}()
	// 另一侧反复「stop 后重建」（模拟 setTimer 的 done 所有权转移）
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			app.stopTimerLocked()
			app.timerMu.Lock()
			app.done = make(chan struct{})
			app.timerMu.Unlock()
			time.Sleep(time.Microsecond)
		}
	}()
	wg.Wait()
}

// 关闭流程开始后，setTimer 不得再拉起任何定时器。
//
// 变异验证：去掉 setTimer 入口的 shuttingDown 检查，本测试会因
// app.ticker != nil 变红。
func TestSetTimerDoesNothingAfterShutdown(t *testing.T) {
	app := newTimerApp(t)
	app.interval = 5
	app.shuttingDown.Store(true)

	// 打开前记下原通道：setTimer 若真的 return，这个通道必须原样保留、
	// 且仍是打开的（不能关闭、也不能被换成新通道）。
	origDone := app.done

	app.setTimer()

	app.timerMu.Lock()
	defer app.timerMu.Unlock()
	if app.ticker != nil {
		t.Fatal("已进入关闭流程后 setTimer 仍拉起了 ticker")
	}
	if app.done != origDone {
		t.Fatal("已进入关闭流程后 setTimer 仍重建/替换了 done 通道")
	}
	// 原通道不能被关闭：关闭说明走了 stopTimerLocked
	select {
	case <-origDone:
		t.Fatal("已进入关闭流程后 setTimer 仍关闭了 done 通道")
	default:
	}
}

// done 为 nil 时 useIntervalTimer 必须直接返回，不能建 ticker。
//
// 不这么做的话，nil 通道的 <-done 永远阻塞，这个 goroutine 只能靠
// ticker.Stop 才退出，而关闭流程已经走完，没人会再 Stop 它 —— goroutine 泄漏。
func TestUseIntervalTimerRefusesNilDone(t *testing.T) {
	app := &App{} // done 是 nil，等价于「已关闭」
	app.interval = 5

	app.useIntervalTimer()

	app.timerMu.Lock()
	defer app.timerMu.Unlock()
	if app.ticker != nil {
		t.Fatal("done 为 nil 时仍建了 ticker，该 goroutine 将无人能停")
	}
}

// 正常路径：未关闭时 stopTimerLocked 应真的关掉 done 并停掉 ticker。
// 没有这条，把 stopTimerLocked 写成空函数也能通过上面几条 —— 假绿。
func TestStopTimerLockedActuallyStops(t *testing.T) {
	app := newTimerApp(t)
	app.ticker = time.NewTicker(time.Hour)
	done := app.done

	app.stopTimerLocked()

	// done 必须真的被关闭
	select {
	case <-done:
	default:
		t.Fatal("stopTimerLocked 没有真正关闭 done")
	}
	app.timerMu.Lock()
	defer app.timerMu.Unlock()
	if app.ticker != nil {
		t.Fatal("stopTimerLocked 没有清掉 ticker")
	}
}

// 幂等：连续两次调用，第二次是 no-op，不能 panic。
func TestStopTimerLockedIdempotent(t *testing.T) {
	app := newTimerApp(t)
	app.stopTimerLocked()
	app.stopTimerLocked() // 二次调用不得 panic
	app.timerMu.Lock()
	defer app.timerMu.Unlock()
	if app.done != nil {
		t.Fatal("第二次调用应保持 nil")
	}
}
