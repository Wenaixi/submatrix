package save

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/check"
	"github.com/Wenaixi/submatrix/config"
)

// TestReplaceProviderToken 是 save-converter-13 的纯函数回归。
//
// mihomo.yaml 的 provider 直链里嵌着订阅凭据的副本，轮换 api-key /
// subscription-key 后旧 token 恒 401，直到出现一轮有 alive 节点。
func TestReplaceProviderToken(t *testing.T) {
	const content = "url: \"https://sub.example.com/group/g1/all.yaml?token=OLD\"\n"

	got, changed := replaceProviderToken(content, "g1", "NEW")
	if !changed {
		t.Fatal("应报告已改写")
	}
	if strings.Contains(got, "OLD") || !strings.Contains(got, "token=NEW") {
		t.Fatalf("token 未刷新: %s", got)
	}

	// 当前 token 为空时应移除查询串，而不是留一个空 token=
	got, _ = replaceProviderToken(content, "g1", "")
	if strings.Contains(got, "?token=") {
		t.Fatalf("空 token 时应移除查询串: %s", got)
	}

	// 其它组的 provider 直链不能被误改
	other := "url: \"https://sub.example.com/group/g2/all.yaml?token=KEEP\"\n"
	got, changed = replaceProviderToken(other, "g1", "NEW")
	if changed || strings.Contains(got, "NEW") {
		t.Fatalf("不应改动其它组的 token: %s", got)
	}

	// 第三方 provider 的 ?token= 参数必须原样保留（它们的路径不是本组产物）
	third := "url: \"https://api.example.com/subscribe?token=THIRD\"\n"
	got, changed = replaceProviderToken(third, "g1", "NEW")
	if changed || !strings.Contains(got, "token=THIRD") {
		t.Fatalf("误伤了第三方 provider 的 token: %s", got)
	}

	// 组名前缀相同的其它组（g10）不能被 g1 的规则命中：后缀必须完整匹配
	sim := "url: \"https://sub.example.com/group/g10/all.yaml?token=KEEP\"\n"
	got, changed = replaceProviderToken(sim, "g1", "NEW")
	if changed {
		t.Fatalf("组名 g1 误伤了 g10 的 token: %s", got)
	}
}

// TestZeroAliveRefreshesProviderToken 锁定零可用轮次的落盘行为：
// 不重写 mihomo.yaml（模板失败会把策略组降级成裸节点列表），
// 但必须把其中的 provider token 换成当前订阅凭据。
func TestZeroAliveRefreshesProviderToken(t *testing.T) {
	outDir := saveGroupTestEnv(t)
	grp := config.ResolvedGroupConfig{Name: "token-refresh", RulePreset: config.RulePresetDirectPure}
	groupDir := filepath.Join(outDir, "groups", grp.Name)

	config.GlobalConfig.PublicURL = "https://sub.example.com"
	config.GlobalConfig.SubscriptionKey = ""
	config.GlobalConfig.APIKey = "old-token"

	// 第一轮：写出 all.yaml 与 mihomo.yaml，建立「磁盘上已有可用产物」的现状。
	config.GlobalConfig.APIKey = "old-token"
	SaveGroup(grp, []check.Result{
		{Proxy: map[string]any{"name": "alive-1", "type": "http", "server": "1.1.1.1", "port": 80}},
	}, nil)

	// 用带旧 token 的 mihomo.yaml 覆盖，模拟上一轮落盘的产物。
	mihomo := "proxy-providers:\n" +
		"  ProviderALL:\n" +
		"    url: \"https://sub.example.com/group/token-refresh/all.yaml?token=old-token\"\n" +
		"proxy-groups:\n  - {name: G, type: select, proxies: [DIRECT]}\n"
	if err := os.WriteFile(filepath.Join(groupDir, "mihomo.yaml"), []byte(mihomo), 0644); err != nil {
		t.Fatalf("准备 mihomo.yaml 失败: %v", err)
	}

	// 管理员轮换 api-key，恰好本轮零可用。
	config.GlobalConfig.APIKey = "new-token"
	SaveGroup(grp, nil, nil)

	data, err := os.ReadFile(filepath.Join(groupDir, "mihomo.yaml"))
	if err != nil {
		t.Fatalf("mihomo.yaml 读取失败: %v", err)
	}
	body := string(data)
	if strings.Contains(body, "old-token") {
		t.Errorf("mihomo.yaml 仍带旧 token，provider 直链恒 401: %s", body)
	}
	if !strings.Contains(body, "new-token") {
		t.Errorf("mihomo.yaml 未刷新为新 token: %s", body)
	}
	if !strings.Contains(body, "proxy-providers") {
		t.Errorf("mihomo.yaml 被降级成裸节点列表（策略组丢失）: %s", body)
	}
}
