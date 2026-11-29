package save

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goccy/go-yaml"
	"github.com/Wenaixi/submatrix/check"
	"github.com/Wenaixi/submatrix/config"
)

func TestMergeMihomoTemplateKeepsRules(t *testing.T) {
	template := []byte("proxy-groups:\n  - name: auto\n    type: select\n    proxies:\n      - DIRECT\nrules:\n  - MATCH,DIRECT\n")
	proxies := []map[string]any{
		{
			"name":   "node-a",
			"type":   "ss",
			"server": "1.1.1.1",
			"port":   443,
		},
	}

	data, err := mergeMihomoTemplate(template, proxies)
	if err != nil {
		t.Fatalf("mergeMihomoTemplate returned error: %v", err)
	}

	var parsed map[string]any
	if err := yaml.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("failed to parse merged yaml: %v", err)
	}

	if _, ok := parsed["proxy-groups"]; !ok {
		t.Fatalf("expected merged yaml to contain proxy-groups")
	}
	if _, ok := parsed["rules"]; !ok {
		t.Fatalf("expected merged yaml to contain rules")
	}
}

func TestMergeMihomoTemplateEmptyProxies(t *testing.T) {
	// 极端：空节点列表合并，不应 panic 且保留模板
	template := []byte("proxy-groups:\n  - name: auto\nrules:\n  - MATCH,DIRECT\n")
	data, err := mergeMihomoTemplate(template, nil)
	if err != nil {
		t.Fatalf("mergeMihomoTemplate(nil) error: %v", err)
	}
	if len(data) == 0 {
		t.Fatalf("mergeMihomoTemplate(nil) 返回空")
	}
}

func TestSaveGroupAllSkipped(t *testing.T) {
	// 极端：全部节点 skipped=true（被过滤协议），
	// all-raw.yaml 应保留全部，all.yaml 应为空
	if config.GlobalConfig == nil {
		config.GlobalConfig = &config.Config{}
	}
	original := *config.GlobalConfig
	t.Cleanup(func() { *config.GlobalConfig = original })
	outDir := t.TempDir()
	config.GlobalConfig.OutputDir = outDir
	config.GlobalConfig.ConfigDir = t.TempDir()
	config.GlobalConfig.RenameNode = false

	// 用 check.Result 构造真实结果
	results := []check.Result{
		{Proxy: map[string]any{"name": "http-a", "type": "http", "server": "1.1.1.1", "port": 80, "skipped": true}},
		{Proxy: map[string]any{"name": "http-b", "type": "http", "server": "2.2.2.2", "port": 80, "skipped": true}},
	}

	grp := config.ResolvedGroupConfig{
		Name:            "skip-all",
		FilterProtocols: []string{"http"},
		RulePreset:      config.RulePresetDirectPure, // 免模板融合
	}
	SaveGroup(grp, results, nil)

	groupDir := filepath.Join(outDir, "groups", "skip-all")

	// all-raw.yaml 应含 2 个节点
	rawData, err := os.ReadFile(filepath.Join(groupDir, "all-raw.yaml"))
	if err != nil {
		t.Fatalf("all-raw.yaml 缺失: %v", err)
	}
	var rawDoc map[string]any
	if err := yaml.Unmarshal(rawData, &rawDoc); err != nil {
		t.Fatalf("all-raw.yaml 解析失败: %v", err)
	}
	if n := len(rawDoc["proxies"].([]any)); n != 2 {
		t.Fatalf("all-raw.yaml 应含 2 节点, 实际 %d", n)
	}

	// all.yaml 应为空（无已检测节点）
	allData, err := os.ReadFile(filepath.Join(groupDir, "all.yaml"))
	if err != nil {
		t.Fatalf("all.yaml 缺失: %v", err)
	}
	var allDoc map[string]any
	if err := yaml.Unmarshal(allData, &allDoc); err != nil {
		t.Fatalf("all.yaml 解析失败: %v", err)
	}
	if n := len(allDoc["proxies"].([]any)); n != 0 {
		t.Fatalf("all.yaml 应含 0 节点（全部 skipped）, 实际 %d", n)
	}
}

func TestSaveGroupSuccessLimitTakesRaw(t *testing.T) {
	// 极端：SuccessLimit=1 但所有节点 skipped ——
	// all-raw 不受限全量，all 为空
	if config.GlobalConfig == nil {
		config.GlobalConfig = &config.Config{}
	}
	original := *config.GlobalConfig
	t.Cleanup(func() { *config.GlobalConfig = original })
	outDir := t.TempDir()
	config.GlobalConfig.OutputDir = outDir
	config.GlobalConfig.ConfigDir = t.TempDir()

	results := []check.Result{
		{Proxy: map[string]any{"name": "a", "type": "http", "server": "1.1.1.1", "port": 80, "skipped": true}},
		{Proxy: map[string]any{"name": "b", "type": "http", "server": "2.2.2.2", "port": 80, "skipped": true}},
	}
	grp := config.ResolvedGroupConfig{
		Name:            "limit-skip",
		FilterProtocols: []string{"http"},
		RulePreset:      config.RulePresetDirectPure,
		SuccessLimit:    1,
	}
	SaveGroup(grp, results, nil)

	groupDir := filepath.Join(outDir, "groups", "limit-skip")
	rawData, _ := os.ReadFile(filepath.Join(groupDir, "all-raw.yaml"))
	var rawDoc map[string]any
	_ = yaml.Unmarshal(rawData, &rawDoc)
	if n := len(rawDoc["proxies"].([]any)); n != 2 {
		t.Fatalf("all-raw.yaml 应含 2 节点（不受 limit 限制）, 实际 %d", n)
	}
}
// TestNodesViewNeverLeaksCredentials 固化记忆库第 18 节的安全承诺：
// nodes-view.json 是前端展示载荷，绝不能含任何凭据。
//
// 为什么需要这条测试：buildNodeViewPayload 是**白名单结构体**（只挑 8 个
// 字段），这正是它的安全边界。若将来有人图省事把整个 map 塞进去
// （比如加个 `Raw map[string]any`），凭据就会随前端接口一起泄露，
// 而现有测试一条都发现不了。
func TestNodesViewNeverLeaksCredentials(t *testing.T) {
	nodes := []map[string]any{
		{
			"name":      "node-1",
			"raw_name":  "原始名",
			"type":      "vless",
			"server":    "example.com",
			"port":      443,
			"network":   "ws",
			"_state":    "alive",
			"password":  "super-secret-password",
			"uuid":      "550e8400-e29b-41d4-a716-446655440000",
			"private-key": "-----BEGIN PRIVATE KEY-----",
			"psk":       "psk-secret",
			"auth":      "auth-token",
			"username":  "upstream-user",
		},
		{
			"name":    "node-2",
			"type":    "hysteria2",
			"server":  "1.2.3.4",
			"port":    8443,
			"_state":  "slipped",
			"password": "another-secret",
		},
	}

	payload := buildNodeViewPayload("test-group", nodes, []int{1234, 0})

	// 序列化成 JSON 后逐项检查——结构体字段白名单若有遗漏，
	// 这里会立刻暴露（而不是等到线上接口返回了才被发现）。
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("序列化失败: %v", err)
	}
	txt := string(raw)

	for _, secret := range []string{
		"super-secret-password", "550e8400-e29b-41d4-a716-446655440000",
		"PRIVATE KEY", "psk-secret", "auth-token", "upstream-user", "another-secret",
	} {
		if strings.Contains(txt, secret) {
			t.Errorf("nodes-view 不应含凭据 %q，实际 JSON:\n%s", secret, txt)
		}
	}

	// 该有的展示字段必须在（否则白名单收得太紧，前端拿不到东西）
	for _, want := range []string{"node-1", "vless", "example.com"} {
		if !strings.Contains(txt, want) {
			t.Errorf("nodes-view 缺少展示字段 %q，实际 JSON:\n%s", want, txt)
		}
	}

	// 统计口径必须自洽
	if payload.Total != 2 {
		t.Errorf("Total = %d, want 2", payload.Total)
	}
	if payload.Alive != 1 {
		t.Errorf("Alive = %d, want 1", payload.Alive)
	}
}
