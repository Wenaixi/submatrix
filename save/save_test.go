package save

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/check"
	"github.com/Wenaixi/submatrix/config"
	"github.com/goccy/go-yaml"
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
			"name":        "node-1",
			"raw_name":    "原始名",
			"type":        "vless",
			"server":      "example.com",
			"port":        443,
			"network":     "ws",
			"_state":      "alive",
			"password":    "super-secret-password",
			"uuid":        "550e8400-e29b-41d4-a716-446655440000",
			"private-key": "-----BEGIN PRIVATE KEY-----",
			"psk":         "psk-secret",
			"auth":        "auth-token",
			"username":    "upstream-user",
		},
		{
			"name":     "node-2",
			"type":     "hysteria2",
			"server":   "1.2.3.4",
			"port":     8443,
			"_state":   "slipped",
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

// TestStripInternalStateRemovesRawName 固化「内部字段不进客户端产物」的契约。
//
// 背景：check/check.go 的 updateProxyName 在重命名前把机场原名写进
// res.Proxy["raw_name"]，供前端节点明细展示溯源。但 raw_name 不属于
// Clash/Mihomo 的 proxy schema —— 实测某分享链接的 all.yaml 在客户端解析时
// 正是在 raw_name 那一行报错，导致整个订阅不可用。
//
// 这条测试守住两点：
//  1. 写进客户端的产物（经 stripInternalState）不含 raw_name 与其它内部标记
//  2. 节点明细（直接读未剥离的 map）仍然拿得到 raw_name
func TestStripInternalStateRemovesRawName(t *testing.T) {
	src := map[string]any{
		"name":          "🇭🇰HK²_1|免费A",
		"raw_name":      "🇮🇹IT_1|1.6MB/s",
		"type":          "ss",
		"server":        "202.50.253.63",
		"port":          19999,
		"_state":        "alive",
		"_state_reason": "测试原因",
		"skipped":       true,
	}

	got := stripInternalState(src)

	for _, internal := range []string{"raw_name", "_state", "_state_reason", "skipped"} {
		if _, exists := got[internal]; exists {
			t.Errorf("产物不应包含内部字段 %q", internal)
		}
	}
	// 客户端需要的业务字段必须保留
	for _, keep := range []string{"name", "type", "server", "port"} {
		if _, exists := got[keep]; !exists {
			t.Errorf("产物不应丢失业务字段 %q", keep)
		}
	}

	// 剥离必须返回新 map，不能改动入参——否则节点明细就读不到 raw_name
	if _, still := src["raw_name"]; !still {
		t.Fatal("stripInternalState 修改了入参 map，节点明细将拿不到 raw_name")
	}

	// 端到端确认：明细页仍能读到原名
	payload := buildNodeViewPayload("g", []map[string]any{src}, []int{0})
	if payload.Nodes[0].RawName != "🇮🇹IT_1|1.6MB/s" {
		t.Errorf("节点明细应保留原始名，实际 %q", payload.Nodes[0].RawName)
	}
}

// TestNodesViewCarriesCleanSource 锁定 nodes-view.json 新增的 source 字段：
// 它必须来自已脱敏的 sub_url（净地址，不带查询串/userinfo），且不能顺手把
// 其它凭据字段带进白名单。
func TestNodesViewCarriesCleanSource(t *testing.T) {
	nodes := []map[string]any{{
		"name":     "node-1",
		"type":     "vless",
		"server":   "example.com",
		"port":     443,
		"_state":   "alive",
		"sub_url":  "https://sub.example.com/link",
		"password": "top-secret-password",
	}}
	payload := buildNodeViewPayload("g", nodes, []int{0})
	if payload.Nodes[0].Source != "https://sub.example.com/link" {
		t.Fatalf("source = %q, want https://sub.example.com/link", payload.Nodes[0].Source)
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("序列化失败: %v", err)
	}
	txt := string(raw)
	if !strings.Contains(txt, `"source":"https://sub.example.com/link"`) {
		t.Errorf("JSON 应含 source 字段，实际 %s", txt)
	}
	if strings.Contains(txt, "sub_url") {
		t.Errorf("内部键名 sub_url 不应出现在 nodes-view 输出，实际 %s", txt)
	}
	if strings.Contains(txt, "top-secret-password") {
		t.Errorf("nodes-view 不得泄露凭据，实际 %s", txt)
	}
	// 旧文件或缺少 sub_url 的节点：source 为空且不报错。
	legacy := buildNodeViewPayload("g", []map[string]any{{"name": "old", "_state": "alive"}}, []int{0})
	if legacy.Nodes[0].Source != "" {
		t.Errorf("无 sub_url 时 source 应为空，实际 %q", legacy.Nodes[0].Source)
	}
}

// TestNodesViewSanitizesDirtySubURL 防旧 history.yaml 里带凭据的 sub_url
// 经节点明细/统计接口原样外泄：Source 必须走 stripQuery 同口径脱敏。
func TestNodesViewSanitizesDirtySubURL(t *testing.T) {
	nodes := []map[string]any{{
		"name":    "node-dirty",
		"type":    "vless",
		"server":  "example.com",
		"port":    443,
		"_state":  "alive",
		"sub_url": "https://user:secretpass@sub.example.com/link?token=tok123#tag",
	}}
	payload := buildNodeViewPayload("g", nodes, []int{0})
	want := "https://sub.example.com/link#tag"
	if payload.Nodes[0].Source != want {
		t.Fatalf("Source = %q, want %q（必须脱敏）", payload.Nodes[0].Source, want)
	}
	raw, _ := json.Marshal(payload)
	for _, leak := range []string{"tok123", "secretpass", "user:"} {
		if strings.Contains(string(raw), leak) {
			t.Errorf("Source 泄露敏感片段 %q: %s", leak, string(raw))
		}
	}
}

// TestValidGroupName 表驱动锁定 save 落盘前的组名校验：
// 合法字符集、路径穿越、Windows 保留名（不区分大小写）三类。
// 判据已收敛到 config.ValidateGroupName，本测试防它被重新分散实现。
func TestValidGroupName(t *testing.T) {
	good := []string{"mtf", "free-a", "ALL_IN_ONE", "a1", "Group_2-x"}
	bad := []string{"", "..", "../x", `a\b`, "a/b", "a b", "组名", "CON", "con", "COM1", "LPT9", "nul"}
	for _, n := range good {
		if !validGroupName(n) {
			t.Errorf("合法组名被拒: %q", n)
		}
	}
	for _, n := range bad {
		if validGroupName(n) {
			t.Errorf("非法组名被放行: %q", n)
		}
	}
}
