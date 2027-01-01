package proxies

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/config"
)

// installFakeGroupFetcher 注入可控的拉取实现，测试结束自动还原。
// 只在同包测试里使用；本包没有 t.Parallel 用例，替换包级变量是安全的。
func installFakeGroupFetcher(t *testing.T, fake func(rawURL, proxyURL string, proxyExplicit bool) ([]byte, error)) {
	t.Helper()
	old := fetchGroupSubURL
	fetchGroupSubURL = fake
	t.Cleanup(func() { fetchGroupSubURL = old })
}

// groupTestURLs 生成 n 条互不相同的绝对地址（不同 host 避免与其它用例的统计键互撞）。
func groupTestURLs(host string, n int) []string {
	urls := make([]string, n)
	for i := range urls {
		urls[i] = fmt.Sprintf("https://%s/sub/%d", host, i)
	}
	return urls
}

// urlTailIndex 取下 URL 最后一段数字，作为 fake 的区分依据。
func urlTailIndex(rawURL string) int {
	i := strings.LastIndexByte(rawURL, '/')
	n, _ := strconv.Atoi(rawURL[i+1:])
	return n
}

// fakeSubYAML 造 count 个互不重复的 ss 节点：server 与 password 都带 seed，
// 保证跨 URL 合并时不会被凭证指纹去重。
func fakeSubYAML(seed, count int) []byte {
	var b strings.Builder
	b.WriteString("proxies:\n")
	for j := 0; j < count; j++ {
		fmt.Fprintf(&b, "  - name: u%d-n%d\n", seed, j)
		b.WriteString("    type: ss\n")
		fmt.Fprintf(&b, "    server: 10.%d.%d.7\n", seed, j)
		fmt.Fprintf(&b, "    port: %d\n", 8000+j)
		b.WriteString("    cipher: aes-256-gcm\n")
		fmt.Fprintf(&b, "    password: pw-%d-%d\n", seed, j)
	}
	return []byte(b.String())
}

func clearSubStatsForTest(keys []string) {
	SubStatsMutex.Lock()
	for _, k := range keys {
		delete(SubStats, k)
	}
	SubStatsMutex.Unlock()
}

func readSubStatForTest(key string) SubStat {
	SubStatsMutex.Lock()
	defer SubStatsMutex.Unlock()
	return SubStats[key]
}

// TestFetchGroupProxiesFetchesConcurrently 锁定并发改造本身：
// 旧实现逐 URL 串行，最大在途数恒为 1，本用例失败。
func TestFetchGroupProxiesFetchesConcurrently(t *testing.T) {
	var inFlight, maxInFlight int32
	installFakeGroupFetcher(t, func(rawURL, _ string, _ bool) ([]byte, error) {
		n := atomic.AddInt32(&inFlight, 1)
		for {
			m := atomic.LoadInt32(&maxInFlight)
			if n <= m || atomic.CompareAndSwapInt32(&maxInFlight, m, n) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
		atomic.AddInt32(&inFlight, -1)
		return fakeSubYAML(urlTailIndex(rawURL), 1), nil
	})

	grp := config.ResolvedGroupConfig{Name: "conc", URLs: groupTestURLs("conc.test", 8)}
	res, err := FetchGroupProxies(grp)
	if err != nil {
		t.Fatalf("FetchGroupProxies 失败: %v", err)
	}
	nodes := res.Nodes
	if len(nodes) != 8 {
		t.Fatalf("应合并 8 个节点，实际 %d", len(nodes))
	}
	got := int(atomic.LoadInt32(&maxInFlight))
	if got < 2 {
		t.Fatalf("应并发拉取，实际最大在途 %d（仍是串行）", got)
	}
	if got > groupFetchConcurrency {
		t.Fatalf("最大在途 %d 超过并发上限 %d", got, groupFetchConcurrency)
	}
}

// TestFetchGroupProxiesPreservesURLOrder 锁定保序：越靠后的 URL 越快返回，
// 任何「谁先完成谁先合并」的实现都会打乱顺序。
func TestFetchGroupProxiesPreservesURLOrder(t *testing.T) {
	installFakeGroupFetcher(t, func(rawURL, _ string, _ bool) ([]byte, error) {
		i := urlTailIndex(rawURL)
		time.Sleep(time.Duration(8-i) * 10 * time.Millisecond)
		return fakeSubYAML(i, 2), nil
	})

	grp := config.ResolvedGroupConfig{Name: "order", URLs: groupTestURLs("order.test", 4)}
	res, err := FetchGroupProxies(grp)
	if err != nil {
		t.Fatalf("FetchGroupProxies 失败: %v", err)
	}
	nodes, rawCount := res.Nodes, res.RawCount
	if rawCount != 8 {
		t.Fatalf("原始计数应为 8，实际 %d", rawCount)
	}
	var got []string
	for _, n := range nodes {
		got = append(got, fmt.Sprintf("%v", n["name"]))
	}
	want := []string{"u0-n0", "u0-n1", "u1-n0", "u1-n1", "u2-n0", "u2-n1", "u3-n0", "u3-n1"}
	if !slices.Equal(got, want) {
		t.Fatalf("合并顺序必须与输入顺序一致\n got=%v\nwant=%v", got, want)
	}
}

// TestFetchGroupProxiesErrorAndStatsSemantics 锁定错误口径与统计口径：
// 有成功源时整体不报错；失败源的 ErrMsg 与成功源的 Total 与串行版一致。
func TestFetchGroupProxiesErrorAndStatsSemantics(t *testing.T) {
	base := "https://errsem.test/sub/"
	keys := []string{base + "0", base + "1", base + "2", base + "3"}
	clearSubStatsForTest(keys)
	t.Cleanup(func() { clearSubStatsForTest(keys) })

	installFakeGroupFetcher(t, func(rawURL, _ string, _ bool) ([]byte, error) {
		switch urlTailIndex(rawURL) {
		case 0:
			return nil, errors.New("boom-0")
		case 1:
			return []byte("这不是任何已知订阅格式"), nil
		default:
			return fakeSubYAML(urlTailIndex(rawURL), 2), nil
		}
	})

	grp := config.ResolvedGroupConfig{Name: "err-sem", URLs: keys}
	res, err := FetchGroupProxies(grp)
	if err != nil {
		t.Fatalf("仍有成功源时不应整体报错: %v", err)
	}
	nodes, rawCount := res.Nodes, res.RawCount
	if len(nodes) != 4 || rawCount != 4 {
		t.Fatalf("应保留两个成功源的 4 个节点，实际 nodes=%d raw=%d", len(nodes), rawCount)
	}
	if st := readSubStatForTest(keys[0]); !strings.Contains(st.ErrMsg, "boom-0") {
		t.Fatalf("拉取失败的源必须留痕 boom-0，实际 ErrMsg=%q", st.ErrMsg)
	}
	if st := readSubStatForTest(keys[1]); !strings.Contains(st.ErrMsg, "失败节点 1") {
		t.Fatalf("解析失败的源必须留痕失败节点数，实际 ErrMsg=%q", st.ErrMsg)
	}
	for _, k := range keys[2:] {
		if st := readSubStatForTest(k); st.Total != 2 {
			t.Fatalf("%s 的 Total 应为 2，实际 %d", k, st.Total)
		}
	}
}

// TestFetchGroupProxiesAllFailReportsLastError 锁定 lastErr 的「按输入顺序最后一条」语义：
// 并发完成后若按完成顺序写 lastErr，错误内容会漂移。
func TestFetchGroupProxiesAllFailReportsLastError(t *testing.T) {
	installFakeGroupFetcher(t, func(rawURL, _ string, _ bool) ([]byte, error) {
		i := urlTailIndex(rawURL)
		if i == 0 {
			time.Sleep(20 * time.Millisecond) // 0 号最慢：完成顺序与输入顺序相反
		}
		return nil, fmt.Errorf("boom-%d", i)
	})

	grp := config.ResolvedGroupConfig{Name: "all-fail", URLs: groupTestURLs("allfail.test", 3)}
	_, err := FetchGroupProxies(grp)
	if err == nil {
		t.Fatal("全部源失败必须报错")
	}
	if !strings.Contains(err.Error(), "boom-2") {
		t.Fatalf("应汇报输入顺序最后一条失败（boom-2），实际: %v", err)
	}
	if strings.Contains(err.Error(), "boom-0") {
		t.Fatalf("不应汇报更早的失败（boom-0），实际: %v", err)
	}
}

// TestFetchGroupProxiesBoundsBufferedResults 锁内存上限：并发窗口在「合并」之后才释放，
// 因此 0 号卡住时已拉完但未合并的结果不会无限堆积，最多启动 groupFetchConcurrency 条。
// 旧串行实现只启动 1 条，本用例在等待第 2 条时失败。
func TestFetchGroupProxiesBoundsBufferedResults(t *testing.T) {
	release := make(chan struct{})
	started := make(chan int, 32)
	installFakeGroupFetcher(t, func(rawURL, _ string, _ bool) ([]byte, error) {
		i := urlTailIndex(rawURL)
		started <- i
		if i == 0 {
			<-release
		}
		return fakeSubYAML(i, 1), nil
	})
	// 后进先出：本 cleanup 注册在 installFakeGroupFetcher 之后，因此先于还原
	// fetchGroupSubURL 执行。只提前 close(release) 不够：被唤醒的 worker 还可能
	// 继续发起新的拉取，此时包级变量若已还原就会打真实网络。必须先等 goroutine 退出。
	fetchDone := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-release: // 已关闭
		default:
			close(release)
		}
		select {
		case <-fetchDone:
		case <-time.After(5 * time.Second):
		}
	})

	grp := config.ResolvedGroupConfig{Name: "window", URLs: groupTestURLs("window.test", 8)}
	done := make(chan error, 1)
	go func() {
		defer close(fetchDone)
		_, err := FetchGroupProxies(grp)
		done <- err
	}()

	for k := 0; k < groupFetchConcurrency; k++ {
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatalf("并发窗口未填满：只启动了 %d 条拉取", k)
		}
	}
	select {
	case i := <-started:
		t.Fatalf("0 号结果尚未合并就启动了第 %d 条拉取：已拉完的结果无上限堆积（内存窗口失效）", i)
	case <-time.After(100 * time.Millisecond):
	}

	close(release)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("FetchGroupProxies 失败: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("FetchGroupProxies 未在限时内返回（可能存在 goroutine 泄漏）")
	}
}
