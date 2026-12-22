package assets

import (
	"encoding/json"
	"testing"

	"github.com/Wenaixi/submatrix/config"
	"github.com/Wenaixi/submatrix/utils"
)

// storeGhProxyUsedForTest 通过探测注入点写入 utils 的 ghProxyUsed。
// 该变量是 utils 包内私有、没有导出写入口，assets 测试只能走 GetGhProxy
// 的真实路径写入；测试结束必须把旧值写回，避免污染同包其它用例。
func storeGhProxyUsedForTest(t *testing.T, value string) {
	t.Helper()
	utils.SetFindBestGhProxyForTest(func(string, bool) utils.FindBestGhProxyResult {
		return utils.FindBestGhProxyResult{OK: true, ProxyUsed: value}
	})
	defer utils.SetFindBestGhProxyForTest(nil)
	oldCfg := config.Current()
	config.Store(&config.Config{GithubProxy: "seed.invalid"})
	defer func() { config.Store(oldCfg) }()
	utils.GetGhProxy()
}

// glue-1：MaxMind 更新路径曾直接拼全局配置.GithubProxy：
// 只配 ghproxy-group 时拼出裸地址，缺 scheme 或尾斜杠时拼出非法 URL。
// 修复后统一走 utils.WarpURL，四种形态都必须正确。
func TestMMDBAssetDownloadURLNormalizesGhProxy(t *testing.T) {
	const raw = "https://github.com/mojolabs-id/GeoLite2-Database/releases/download/2026.01/GeoLite2-Country.mmdb"

	var rel githubRelease
	if err := json.Unmarshal([]byte(`{"assets":[{"name":"GeoLite2-Country.mmdb","browser_download_url":"`+raw+`"}]}`), &rel); err != nil {
		t.Fatalf("构造 release 失败: %v", err)
	}

	oldCfg := config.Current()
	oldUsed := utils.GithubProxyUsed()
	oldAvailable := utils.IsGhProxyAvailable.Load()
	storeGhProxyUsedForTest(t, "") // 隔离：先保证回退分支可测
	t.Cleanup(func() {
		storeGhProxyUsedForTest(t, oldUsed)
		config.Store(oldCfg)
		utils.IsGhProxyAvailable.Store(oldAvailable)
	})

	// 不使用代理：保持资产原始地址。
	config.Store(&config.Config{})
	if got := mmdbAssetDownloadURL(rel, false); got != raw {
		t.Fatalf("不启用代理应返回原始地址，got %q", got)
	}

	// 无 scheme：补 https://。
	config.Store(&config.Config{GithubProxy: "gh.example"})
	if got, want := mmdbAssetDownloadURL(rel, true), "https://gh.example/"+raw; got != want {
		t.Fatalf("无 scheme 的代理应补全，got %q want %q", got, want)
	}

	// 无尾斜杠：补 /。
	config.Store(&config.Config{GithubProxy: "https://gh.example"})
	if got, want := mmdbAssetDownloadURL(rel, true), "https://gh.example/"+raw; got != want {
		t.Fatalf("无尾斜杠的代理应补全，got %q want %q", got, want)
	}

	// 只配 ghproxy-group：配置值为空，必须用探测命中的归一化值。
	config.Store(&config.Config{GithubProxyGroup: []string{"https://group.example"}})
	utils.SetFindBestGhProxyForTest(func(string, bool) utils.FindBestGhProxyResult {
		return utils.FindBestGhProxyResult{OK: true, ProxyUsed: "https://group.example/"}
	})
	if !utils.GetGhProxy() {
		t.Fatal("注入的可用代理应使 GetGhProxy 返回 true")
	}
	utils.SetFindBestGhProxyForTest(nil)
	if got, want := mmdbAssetDownloadURL(rel, true), "https://group.example/"+raw; got != want {
		t.Fatalf("应使用探测命中的代理，got %q want %q", got, want)
	}
}
