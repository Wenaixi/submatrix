package save

// 2026-12-20 性能优化残留修复的回归：
// 优化把模板流水线改成单次 Unmarshal 后，校验函数拿到的已解析 map 里，
// proxies 是 Go 切片而不是 YAML 反序列化出的 []any，口径必须同时覆盖两者。

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/config"
)

// TestGroupNamesFromProductionPath 走生产路径：buildGroupMihomoYAML 把
// []map[string]any 直接塞进 merged["proxies"]（不经过 YAML 反序列化），
// groupNames 必须同样认得这个类型。否则节点名集合恒为空，
// 规则目标/策略组成员写节点名会被误判不存在，整份模板校验失败并降级为裸节点列表。
func TestGroupNamesFromProductionPath(t *testing.T) {
	outDir := saveGroupTestEnv(t)
	config.Mutate(func(c *config.Config) { c.PublicURL = "https://sub.example.com" })
	tpl := "proxy-groups:\n  - name: G1\n    type: select\n    proxies: [DIRECT]\nrules:\n  - MATCH,node-a\n"
	if err := os.WriteFile(filepath.Join(outDir, "Mihomo-Rules-126.yaml"), []byte(tpl), 0o644); err != nil {
		t.Fatal(err)
	}
	grp := config.ResolvedGroupConfig{Name: "groupnames-prod", RulePreset: config.RulePresetProFull}
	proxies := []map[string]any{{
		"name": "node-a", "type": "ss", "server": "1.2.3.4", "port": 8388,
		"cipher": "aes-256-gcm", "password": "p",
	}}
	out, err := buildGroupMihomoYAML(grp, proxies)
	if err != nil {
		t.Fatalf("规则目标引用节点名时不应校验失败: %v", err)
	}
	if !strings.Contains(string(out), "G1") || !strings.Contains(string(out), "MATCH,node-a") {
		t.Fatalf("策略组与规则应保留:\n%s", out)
	}
}

// TestValidateRenderedTemplateNormalizesGoSlices 锁定 proxy-groups 及其成员列表
// 的两种形态：YAML 反序列化得到 []any，Go 侧直接写入的是 []map[string]any / []string。
// 只认 []any 会让整段引用校验在 Go 形态下静默跳过。
func TestValidateRenderedTemplateNormalizesGoSlices(t *testing.T) {
	// 生产路径：策略组成员写节点名必须放行，不能被误判成悬空。
	outDir := saveGroupTestEnv(t)
	config.Mutate(func(c *config.Config) { c.PublicURL = "https://sub.example.com" })
	tpl := "proxy-groups:\n  - name: G1\n    type: select\n    proxies: [node-a]\nrules:\n  - MATCH,G1\n"
	if err := os.WriteFile(filepath.Join(outDir, "Mihomo-Rules-126.yaml"), []byte(tpl), 0o644); err != nil {
		t.Fatal(err)
	}
	grp := config.ResolvedGroupConfig{Name: "proxygroups-prod", RulePreset: config.RulePresetProFull}
	proxies := []map[string]any{{
		"name": "node-a", "type": "ss", "server": "1.2.3.4", "port": 8388,
		"cipher": "aes-256-gcm", "password": "p",
	}}
	if _, err := buildGroupMihomoYAML(grp, proxies); err != nil {
		t.Fatalf("策略组成员引用节点名时不应校验失败: %v", err)
	}

	// Go 切片形态的合法引用：不应报错。
	if err := validateRenderedTemplateMap(map[string]any{
		"proxy-groups": []map[string]any{{"name": "G1", "proxies": []string{"node-a"}}},
		"proxies":      []map[string]any{{"name": "node-a"}},
	}); err != nil {
		t.Fatalf("Go 切片形态的合法引用不应报错: %v", err)
	}

	// Go 切片形态的悬空引用：必须被抓住，否则校验等于没跑。
	if err := validateRenderedTemplateMap(map[string]any{
		"proxy-groups": []map[string]any{{"name": "G1", "use": []string{"missing-provider"}}},
	}); err == nil || !strings.Contains(err.Error(), "missing-provider") {
		t.Fatalf("Go 切片形态的悬空 provider 应被校验出来, err=%v", err)
	}
	if err := validateRenderedTemplateMap(map[string]any{
		"proxy-groups": []map[string]any{{"name": "G1", "proxies": []string{"missing-node"}}},
	}); err == nil || !strings.Contains(err.Error(), "missing-node") {
		t.Fatalf("Go 切片形态的悬空成员应被校验出来, err=%v", err)
	}
}

// TestWriteGroupFileSkipsIdenticalRewrite 锁定「同内容跳过重写」：
// 内容没变时不产生新版本（mtime 不变、不写 .prev），
// 避免白白付出 1 读 2 写 3 rename。
func TestWriteGroupFileSkipsIdenticalRewrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "all.yaml")
	data := []byte("proxies: []\n")
	if !writeGroupFile(path, data) {
		t.Fatal("首次写入应成功")
	}
	old := time.Date(2000, 1, 1, 0, 0, 0, 0, time.Local)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if !writeGroupFile(path, data) {
		t.Fatal("同内容重写应返回成功")
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !st.ModTime().Equal(old) {
		t.Fatalf("同内容不应重写，mtime=%v", st.ModTime())
	}
	if _, err := os.Stat(path + ".prev"); !os.IsNotExist(err) {
		t.Fatalf("同内容不应产生 .prev 备份，stat err=%v", err)
	}
}

// TestWriteGroupFileAlwaysRewritesNodesView 锁定例外：
// 前端展示 nodes-view.json 的 mtime，同内容也必须刷新。
func TestWriteGroupFileAlwaysRewritesNodesView(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nodes-view.json")
	data := []byte("{}\n")
	if !writeGroupFile(path, data) {
		t.Fatal("首次写入应成功")
	}
	old := time.Date(2000, 1, 1, 0, 0, 0, 0, time.Local)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if !writeGroupFile(path, data) {
		t.Fatal("nodes-view 重写应返回成功")
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.ModTime().Equal(old) {
		t.Fatal("nodes-view.json 同内容也必须刷新 mtime")
	}
}

// TestWriteGroupFileFallsBackToCopyWhenLinkFails 锁定硬链接失败回退：
// 不支持硬链接的文件系统上，.prev 必须由旧内容整份复制而来，
// 且失败不得阻断主产物写入。
func TestWriteGroupFileFallsBackToCopyWhenLinkFails(t *testing.T) {
	path := filepath.Join(t.TempDir(), "all.yaml")
	oldData := []byte("proxies:\n  - name: old\n")
	newData := []byte("proxies:\n  - name: new\n")
	if !writeGroupFile(path, oldData) {
		t.Fatal("首次写入应成功")
	}
	orig := linkGroupArtifact
	linkGroupArtifact = func(string, string) error { return errors.New("硬链接不可用") }
	t.Cleanup(func() { linkGroupArtifact = orig })

	if !writeGroupFile(path, newData) {
		t.Fatal("硬链接失败不应阻断主写入")
	}
	prev, err := os.ReadFile(path + ".prev")
	if err != nil {
		t.Fatalf(".prev 应由回退复制生成: %v", err)
	}
	if string(prev) != string(oldData) {
		t.Fatalf(".prev 内容应为旧版，got %q", prev)
	}
	cur, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(cur) != string(newData) {
		t.Fatalf("主产物应为新版，got %q", cur)
	}
}
