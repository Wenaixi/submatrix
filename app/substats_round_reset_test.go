package app

import (
	"path/filepath"
	"testing"

	"github.com/Wenaixi/submatrix/config"
	proxyutils "github.com/Wenaixi/submatrix/proxy"
)

// TestSingleGroupRoundResetsSubStats 回归：单组轮必须在轮次入口重置 SubStats。
//
// 失败形态：上一轮/其它组的旧条目连同 ErrMsg 残留到本轮，
// proxy/group_fetch.go 的 mergeSubStatErrMsg 会把旧错误当作「已有失败」保留，
// 本轮同一 URL 即使拉取成功也不清零，旧错误最终混进本轮的检测报告。
//
// 断言两条：
//  1. 旧错被清（轮次入口重置）；
//  2. 本轮刚写入的新错保留（轮末不得再清，否则本轮失败留痕也被抹掉）。
func TestSingleGroupRoundResetsSubStats(t *testing.T) {
	oldCfg := config.GlobalConfig
	enabled := true
	config.GlobalConfig = &config.Config{Groups: []config.GroupConfig{{
		Name:    "sg",
		Enabled: &enabled,
		// 回环字面量在 URL 展开阶段即被拒，不发起任何网络请求；
		// 但失败仍按真实口径写进 SubStats，正好用来验证「新错保留」。
		URLs: []string{"http://127.0.0.1:1/sub.yaml"},
	}}}
	t.Cleanup(func() { config.GlobalConfig = oldCfg })

	proxyutils.SubStatsMutex.Lock()
	oldStats := proxyutils.SubStats
	proxyutils.SubStats = map[string]proxyutils.SubStat{
		"https://old.example.com/prev.yaml": {Total: 7, ErrMsg: "上一轮遗留: i/o timeout"},
	}
	proxyutils.SubStatsMutex.Unlock()
	t.Cleanup(func() {
		proxyutils.SubStatsMutex.Lock()
		proxyutils.SubStats = oldStats
		proxyutils.SubStatsMutex.Unlock()
	})

	app := New("", "", filepath.Join(t.TempDir(), "config.yaml"))
	if err := app.checkProxies("sg"); err != nil {
		t.Fatalf("checkProxies 不应返回错误: %v", err)
	}

	proxyutils.SubStatsMutex.Lock()
	defer proxyutils.SubStatsMutex.Unlock()
	if _, ok := proxyutils.SubStats["https://old.example.com/prev.yaml"]; ok {
		t.Fatal("单组轮未清掉上一轮的旧 SubStats，旧 ErrMsg 会跨轮污染本轮报告")
	}
	if st, ok := proxyutils.SubStats["http://127.0.0.1:1/sub.yaml"]; !ok || st.ErrMsg == "" {
		t.Fatalf("本轮刚写入的失败留痕必须保留，实际: %+v", proxyutils.SubStats)
	}
}
