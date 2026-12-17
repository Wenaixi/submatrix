package check

import (
	"sync"
	"testing"
	"time"
)

// TestCollectResultsRecoversSinglePanic 锁定 R2：注入 panic 的单条目被内层 recover
// 隔离丢弃，后续投递仍被排空收齐，collectResults 在 channel 关闭后正常收尾，
// 发送方不被卡死。删内层 recover（只剩外层）则协程退出，后续两条无人消费即红。
func TestCollectResultsRecoversSinglePanic(t *testing.T) {
	var mu sync.Mutex
	seen := 0
	collectPanicHook = func(r Result) {
		mu.Lock()
		seen++
		n := seen
		mu.Unlock()
		if n == 2 {
			panic("injected collect panic")
		}
	}
	t.Cleanup(func() { collectPanicHook = nil })

	pc := &ProxyChecker{resultChan: make(chan Result, 10)}
	done := make(chan struct{})
	go func() {
		pc.collectResults()
		close(done)
	}()

	// 连续投递 5 条（含第 2 条触发 panic），缓冲足够不阻塞发送方。
	for i := 0; i < 5; i++ {
		pc.resultChan <- Result{Proxy: map[string]any{"name": "n"}}
	}
	close(pc.resultChan)

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("collectResults 未在 channel 关闭后收尾（排空失效）")
	}
	if len(pc.results) != 4 {
		t.Fatalf("panic 条应被 isolated 丢弃、其余 4 条收齐，实际 %d", len(pc.results))
	}
}

// TestCollectResultsOuterPanicDrains 锁定外层恢复：令 collectResults 外层环 panic
// （钩子置于条目处理外层），外层 recover 应启动 drain 排空在途投递，run 收尾不卡死。
func TestCollectResultsOuterPanicDrains(t *testing.T) {
	var mu sync.Mutex
	seen := 0
	collectOuterHook = func(r Result) {
		mu.Lock()
		seen++
		n := seen
		mu.Unlock()
		if n == 2 {
			panic("injected outer collect panic")
		}
	}
	t.Cleanup(func() { collectOuterHook = nil })

	pc := &ProxyChecker{resultChan: make(chan Result, 2)}
	done := make(chan struct{})
	go func() {
		pc.collectResults()
		close(done)
	}()

	// 小缓冲+并发投递：第 2 条触发外层 panic 后，collectResults 退出并启动 drain；
	// 后续投递须被 drain 消费，close 后整体收尾（发送方不永久阻塞即 drain 生效）。
	sendDone := make(chan struct{})
	go func() {
		defer close(sendDone)
		for i := 0; i < 5; i++ {
			pc.resultChan <- Result{Proxy: map[string]any{"name": "n"}}
		}
		close(pc.resultChan)
	}()
	select {
	case <-sendDone:
	case <-time.After(5 * time.Second):
		t.Fatal("外层 panic 后 drain 未排空在途发送（发送方阻塞）")
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("collectResults 外层恢复后未收尾")
	}
}
