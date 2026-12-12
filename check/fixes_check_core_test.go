package check

import (
	"context"
	"net"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/juju/ratelimit"

	"github.com/Wenaixi/submatrix/config"
)

// 本文件覆盖 2026-12-12「检测核心」批次中**已落地**的部分。
//
// 历史背景：本文件曾断言一整套尚未实现的重构（abandonJob / handoff / skipJob /
// guardJob / isAliveResult / aliveSubCounts / resolveYoutubeRegion 等）。
// 那些函数在生产代码里并不存在，导致 CI 的 test 与 vet 编译失败。
// 按「不引入未实现的重构、只保留可验证行为」的原则，这里只保留能与真实符号对上的断言；
// 取消分支收尾三合一、平台标签解析抽取等未落地项已记入 CLAUDE.md 的技术债表。

// newTestChecker 构造只用于收尾/握手机制的最小 ProxyChecker。
// 临时清空 speedON/mediaON，避免进度权重被上一个测试的全局状态污染。
func newTestChecker(total int) *ProxyChecker {
	prevSpeed, prevMedia := speedON, mediaON
	speedON, mediaON = false, false
	pc := NewProxyChecker(total, config.ResolvedGroupConfig{Name: "unit-test"})
	speedON, mediaON = prevSpeed, prevMedia
	return pc
}

// ---- check-core-12：限速桶必须是原子可替换的指针 ----
//
// 读侧在 HTTP transport 的独立 goroutine 里，写侧是 run() 的重建/置 nil。
// 本机没有 C 编译器（cgo 关闭）跑不了 -race，所以这里只做功能性断言；
// 有 gcc 的机器上应补跑：CGO_ENABLED=1 go test -race -run Bucket ./check/

type zeroFillConn struct{ net.Conn }

func (zeroFillConn) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 0
	}
	return len(p), nil
}

func (zeroFillConn) Close() error { return nil }

func TestBucketReadDuringConcurrentReplace(t *testing.T) {
	prev := Bucket.Load()
	defer Bucket.Store(prev)
	Bucket.Store(ratelimit.NewBucketWithRate(1<<20, 1<<20))

	conn := &countingConn{Conn: zeroFillConn{}, readCounter: &atomic.Uint64{}, networkLimit: true}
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

	// 收尾：置 nil 后读侧不得 panic（Load 返回 nil 时按不限速处理）
	Bucket.Store(nil)
	if _, err := conn.Read(buf); err != nil {
		t.Fatalf("Bucket 为 nil 时读侧抛错：%v", err)
	}
}

// ---- check-core-01/03：job.Close 必须幂等释放 ----
//
// 取消分支与正常分支都会走到 Close；底层 mihomo 实例与连接只能释放一次，
// 二次调用不得重复扣减、不得 panic。

func TestProxyJobCloseIsIdempotent(t *testing.T) {
	job := &ProxyJob{Result: Result{Proxy: map[string]any{"name": "n1"}}}
	job.Close()
	job.Close()
	job.Close()

	if job.Result.Proxy != nil {
		t.Fatal("Close 后必须释放节点引用，否则整轮结束时内存无法回收")
	}
}

// ---- check-core-02：全局统计只收真可用节点 ----
//
// CollectGroupAliveNodes 是报告口径的唯一入口。它必须与 save 层同口径：
// _state 存在且不等于 alive 的节点（slow / skipped）不算可用。
// 口径分叉的后果是用户在报告里看到 10 个可用、产物里只有 7 个。

func TestCollectGroupAliveNodesExcludesNonAlive(t *testing.T) {
	ResetGlobalAliveNodes()

	results := []Result{
		{Proxy: map[string]any{"name": "a", "type": "vless", "server": "1.1.1.1", "port": 443, "_state": "alive"}},
		{Proxy: map[string]any{"name": "b", "type": "vless", "server": "2.2.2.2", "port": 443, "_state": "slow"}},
		{Proxy: map[string]any{"name": "c", "type": "vless", "server": "3.3.3.3", "port": 443, "_state": "skipped"}},
		{Proxy: map[string]any{"name": "d", "type": "vless", "server": "4.4.4.4", "port": 443}},
	}
	CollectGroupAliveNodes(results, "unit-test")

	globalAliveMu.Lock()
	n := len(globalAliveNodes)
	globalAliveMu.Unlock()

	// 四个人为不同 server/port 的节点里，只有 a（alive）与 d（无 _state，按可用）
	// 应当进池；b（slow）与 c（skipped）必须被排除。
	if n != 2 {
		t.Fatalf("全局池应收录 2 个可用节点（alive + 无 _state），实得 %d：slow/skipped 被误计会让报告与产物对不上", n)
	}
	ResetGlobalAliveNodes()
}
