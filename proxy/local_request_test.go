package proxies

import (
	"net/url"
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// TestIsLocalRequestRejectsThirdParty 固化「管理凭据不发给第三方订阅源」这条修复。
//
// 原始缺陷：isLocalRequest 把 u.Hostname()（**裸主机名**）传给 utils.IsLocalURL。
// 而 url.Parse("evil.example.com") 的结果是 Host=""、Path="evil.example.com"，
// u.Hostname() 返回**空串** → 命中 IsLocalURL 的 `host == ""` 分支 → 恒返回 true。
// 于是本函数退化成「只看路径是否含 all/history」：任意第三方域名只要
// 路径含 all 就会通过，fetch.go:877 随之把 X-API-Key: config.SubscriptionToken()
// 明文发给它 —— 默认配置 subscription-key 为空时，那就是 api-key（管理凭据）。
func TestIsLocalRequestRejectsThirdParty(t *testing.T) {
	thirdParty := []string{
		"https://evil.example.com/all.yaml",
		"https://attacker.com/subscription/all-list",
		"https://evil.example.com/history.yaml",
		"https://notgithubusercontent.com/all",
		"https://sub-yes.small1999.sbs/study/xuexi/v999/hneko",
	}
	for _, raw := range thirdParty {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatalf("URL 解析失败 %q: %v", raw, err)
		}
		if isLocalRequest(u) {
			t.Errorf("%s 被误判为「本机请求」，会把管理凭据发给第三方", raw)
		}
	}
}

// TestIsLocalRequestAcceptsOwnEndpoint 确认修复没有过度收紧：
// 指向本机监听端口的产物地址必须仍然被识别为本地，否则组间引用会 401。
func TestIsLocalRequestAcceptsOwnEndpoint(t *testing.T) {
	// 本机回环 + 默认监听端口 + 产物路径 —— 三种都应该放行
	local := []string{
		"http://127.0.0.1:8199/group/x/all.yaml",
		"http://localhost:8199/group/x/history.yaml",
		"http://[::1]:8199/group/x/all.yaml",
	}
	for _, raw := range local {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatalf("URL 解析失败 %q: %v", raw, err)
		}
		if !isLocalRequest(u) {
			t.Errorf("%s 本该识别为本机产物，被误拒（会导致组间引用 401）", raw)
		}
	}
}

// TestIsLocalRequestRejectsEmptyHost 回归 P3-F6：
// 主机名为空时旧实现直接跳过主机检查，只剩「端口等于监听口 + 路径含 all/history」，
// 于是 http://:8199/all 会被注入订阅凭据。空主机名不代表本机。
func TestIsLocalRequestRejectsEmptyHost(t *testing.T) {
	old := config.GlobalConfig
	config.GlobalConfig = &config.Config{ListenPort: ":8199"}
	t.Cleanup(func() { config.GlobalConfig = old })

	for _, raw := range []string{
		"http://:8199/all",
		"http://:8199/history",
		"http://:8199/group/x/all.yaml",
	} {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatalf("URL 解析失败 %q: %v", raw, err)
		}
		if isLocalRequest(u) {
			t.Errorf("%s 主机名为空，不得判为本机请求（会注入订阅凭据）", raw)
		}
	}
}
