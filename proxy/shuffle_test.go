package proxies

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"
)

// TestSmartShuffleHonorsConfiguredRand 回归 P3-F1：
// ShuffleConfig.Rand 的注释承诺「传入则用该随机源」，实现却一直用包级随机源。
// 想复现乱序（测试、可复现诊断）时传种子会静默无效。
func TestSmartShuffleHonorsConfiguredRand(t *testing.T) {
	makeItems := func() []map[string]any {
		items := make([]map[string]any, 32)
		for i := range items {
			items[i] = map[string]any{"server": fmt.Sprintf("node-%d.example.com", i)}
		}
		return items
	}
	order := func(seed uint64) []string {
		items := makeItems()
		SmartShuffleByServer(items, ShuffleConfig{Rand: rand.New(rand.NewPCG(seed, seed))})
		names := make([]string, len(items))
		for i, it := range items {
			names[i] = it["server"].(string)
		}
		return names
	}

	if a, b := order(7), order(7); !slices.Equal(a, b) {
		t.Error("同一随机源的相同种子应得到相同顺序：ShuffleConfig.Rand 未被读取")
	}
	if slices.Equal(order(7), order(8)) {
		t.Error("不同种子应得到不同顺序")
	}
}
