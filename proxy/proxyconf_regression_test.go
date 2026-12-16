package proxies

import (
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// TestFetchProxyTriState 回归 proxyconf-8：继承全局走默认策略链（空参），组级显式才独占。
func TestFetchProxyTriState(t *testing.T) {
	inherit := config.ResolveGroup(config.GroupConfig{Name: "g"}, config.Config{SystemProxy: "http://sys:7890"})
	if inherit.FetchProxyExplicit {
		t.Fatal("未配置 fetch-proxy 应为继承态")
	}
	if got := fetchProxyForGroup(inherit); got != "" {
		t.Fatalf("继承态应传空参走默认策略链，得到 %q", got)
	}
	// 显式空串 = 强制直连：Explicit=true 且 FetchProxy=""，不得被判成继承。
	empty := ""
	forced := config.ResolveGroup(config.GroupConfig{Name: "g", FetchProxy: &empty}, config.Config{SystemProxy: "http://sys:7890"})
	if !forced.FetchProxyExplicit || forced.FetchProxy != "" {
		t.Fatalf("显式空串应为强制直连态，explicit=%v proxy=%q", forced.FetchProxyExplicit, forced.FetchProxy)
	}
	if got := fetchProxyForGroup(forced); got != "" {
		t.Fatalf("强制直连态应传空串，得到 %q", got)
	}
	explicitProxy := "http://explicit:1080"
	explicit := config.ResolveGroup(
		config.GroupConfig{Name: "g", FetchProxy: &explicitProxy},
		config.Config{SystemProxy: "http://sys:7890"},
	)
	if !explicit.FetchProxyExplicit {
		t.Fatal("显式 fetch-proxy 应为独占态")
	}
	if got := fetchProxyForGroup(explicit); got != "http://explicit:1080" {
		t.Fatalf("显式态应只走该代理，得到 %q", got)
	}
	def := config.ResolveAllGroups(config.Config{SystemProxy: "http://sys:7890"})[0]
	if def.FetchProxyExplicit || fetchProxyForGroup(def) != "" {
		t.Fatalf("默认组应为继承态，explicit=%v proxy=%q", def.FetchProxyExplicit, fetchProxyForGroup(def))
	}
}

// TestParseFailureLeavesTrace 回归 proxyconf-6：解析失败汇总进 SubStats.ErrMsg，
// 只记错误类型与计数，不记正文/凭据。
func TestParseFailureLeavesTrace(t *testing.T) {
	withGlobalOpts(t, config.Config{})
	SubStatsMutex.Lock()
	delete(SubStats, "https://bad.example.com/sub.yaml")
	SubStatsMutex.Unlock()
	grp := config.ResolvedGroupConfig{
		Name: "trace-g",
		URLs: []string{"https://bad.example.com/sub.yaml?token=secret-token"},
	}
	_, _, err := FetchGroupProxies(grp)
	if err == nil {
		t.Fatal("不可达源应报错")
	}
	SubStatsMutex.Lock()
	st := SubStats["https://bad.example.com/sub.yaml"]
	SubStatsMutex.Unlock()
	if st.ErrMsg == "" {
		t.Fatal("拉取失败必须留痕进 SubStats.ErrMsg")
	}
	if strings.Contains(st.ErrMsg, "secret-token") {
		t.Fatalf("ErrMsg 不得含凭据: %q", st.ErrMsg)
	}
}
