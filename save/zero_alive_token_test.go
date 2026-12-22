package save

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/check"
	"github.com/Wenaixi/submatrix/config"
)

// TestZeroAliveKeepsDiskArtifactsWithoutToken 锁定新凭据链下零可用轮次的落盘行为：
// 不重写 mihomo.yaml（模板失败会把策略组降级成裸节点列表），且盘上文件
// 不含任何凭据——凭据只在网关下载期注入，轮换 subscription-key 无需刷盘。
func TestZeroAliveKeepsDiskArtifactsWithoutToken(t *testing.T) {
	outDir := saveGroupTestEnv(t)
	grp := config.ResolvedGroupConfig{Name: "token-refresh", RulePreset: config.RulePresetDirectPure}
	groupDir := filepath.Join(outDir, "groups", grp.Name)

	config.Mutate(func(c *config.Config) { c.PublicURL = "https://sub.example.com" })

	// 订阅凭据独立于 api-key：轮换的是 subscription-key，盘上产物不应出现它。
	config.Mutate(func(c *config.Config) { c.SubscriptionKey = "old-token" })
	config.Mutate(func(c *config.Config) { c.APIKey = "admin-key" })
	SaveGroup(grp, []check.Result{
		{Proxy: map[string]any{"name": "alive-1", "type": "http", "server": "1.1.1.1", "port": 80}},
	}, nil)

	// 模拟上一轮落盘的产物（新凭据链下直链无 token）。
	mihomo := "proxy-providers:\n" +
		"  ProviderALL:\n" +
		"    url: \"https://sub.example.com/group/token-refresh/all.yaml\"\n" +
		"proxy-groups:\n  - {name: G, type: select, proxies: [DIRECT]}\n"
	if err := os.WriteFile(filepath.Join(groupDir, "mihomo.yaml"), []byte(mihomo), 0644); err != nil {
		t.Fatalf("准备 mihomo.yaml 失败: %v", err)
	}

	// 管理员轮换订阅凭据，恰好本轮零可用：旧产物整份保留，不降级。
	config.Mutate(func(c *config.Config) { c.SubscriptionKey = "new-token" })
	SaveGroup(grp, nil, nil)

	data, err := os.ReadFile(filepath.Join(groupDir, "mihomo.yaml"))
	if err != nil {
		t.Fatalf("mihomo.yaml 读取失败: %v", err)
	}
	body := string(data)
	if strings.Contains(body, "token=") || strings.Contains(body, "old-token") || strings.Contains(body, "new-token") {
		t.Errorf("盘上产物不得含任何凭据: %s", body)
	}
	if !strings.Contains(body, "proxy-providers") {
		t.Errorf("mihomo.yaml 被降级成裸节点列表（策略组丢失）: %s", body)
	}
}
