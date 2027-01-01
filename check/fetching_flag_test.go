package check

// 本文件锁定 B-04：Fetching 标志必须在所有返回路径上复位。
//
// 缺陷形态：CheckGroup 在拉取前 Fetching.Store(true)，而复位语句写在
// 「拉取成功且节点非空」之后。两个提前 return（拉取失败、零节点）
// 都没复位，于是标志永久停在 true，前端一直显示「正在拉取订阅」。
//
// 修法：Fetching.Store(true) 之后立刻 defer 兜底，正常路径仍由显式复位收尾
// （因为 Fetching 的语义是「拉取订阅阶段」，检测阶段开始就该清）。

import (
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// 拉取失败必须复位 Fetching。
//
// 用一个语法合法但必然连不上的地址触发 FetchGroupProxies 报错。
// 变异验证：删掉 `defer Fetching.Store(false)`，本测试变红。
func TestFetchingClearedOnFetchFailure(t *testing.T) {
	defer Fetching.Store(false) // 兜底：测试自身失败也不污染后续

	grp := config.ResolvedGroupConfig{
		Name:       "unit-test-fetch-fail",
		Enabled:    true,
		CheckAlive: false, // 免检模式，不需要 worker 池
		// 指向一个不可能存在的本地端口：连接立刻被拒，拉取必失败
		URLs:    []string{"http://127.0.0.1:1/nonexistent-sub.yaml"},
		Timeout: 2000,
	}

	_, _, _, err := CheckGroup(grp)
	if err == nil {
		// 若居然拉成功了，说明环境异常，这条测试没有意义
		t.Skip("意外拉取成功，跳过（本测试需要拉取失败路径）")
	}

	if Fetching.Load() {
		t.Fatal("拉取失败后 Fetching 仍为 true —— 前端会一直显示「正在拉取订阅」")
	}
}
