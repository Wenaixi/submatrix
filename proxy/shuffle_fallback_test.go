package proxies

import (
	"math/rand/v2"
	"testing"
)

// 回归 proxy-config-4：兜底交换的守卫曾经是 pass 级的 changed，
// 同一轮里前一处冲突交换过后，后续「没有完美候选」的冲突再也不兜底。
//
// 本用例全部节点同 /24：每一对相邻节点都冲突，且任意候选与左侧节点的
// 相似度都是 1.0，永远找不到完美候选，只能走相对最优的兜底交换。
// 因此每处冲突都应交换一次：位置 1 的元素会被一路推到末尾。
func TestSmartShuffleFallbackAppliesPerConflict(t *testing.T) {
	const (
		n    = 8
		seed = uint64(1)
	)
	items := make([]map[string]any, n)
	for i := range items {
		items[i] = map[string]any{"server": "10.0.0.1", "tag": i}
	}

	// 复现函数内部的初始打乱（同一随机源、同一 n，抽签序列一致），
	// 得到 pass 之前的排列：pre[i] 是打乱后位于位置 i 的原始下标。
	pre := make([]int, n)
	for i := range pre {
		pre[i] = i
	}
	rand.New(rand.NewPCG(seed, seed)).Shuffle(n, func(i, j int) {
		pre[i], pre[j] = pre[j], pre[i]
	})

	SmartShuffleByServer(items, ShuffleConfig{
		Passes:     1,
		Threshold:  0.75,
		ScanLimit:  64,
		MinSpacing: 0,
		Rand:       rand.New(rand.NewPCG(seed, seed)),
	})

	// 位置 0 不参与交换。
	if got := items[0]["tag"]; got != pre[0] {
		t.Fatalf("位置 0 的元素 = %v，期望 %v（不应变动）", got, pre[0])
	}
	// 位置 1 的元素在 i=0 被换到 2，之后每个冲突继续把它往后推，最终到 n-1。
	// 旧实现只兜底第一处冲突，pre[1] 会留在位置 2，这里必红。
	if got := items[n-1]["tag"]; got != pre[1] {
		t.Fatalf("位置 %d 的元素 = %v，期望 %v（每处冲突都应兜底交换）",
			n-1, got, pre[1])
	}
}
