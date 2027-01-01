package save

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/check"
	"github.com/Wenaixi/submatrix/config"
)

// cleanupSSNode 构造最小可用的 ss 节点，供六格式真实转出使用。
func cleanupSSNode(name string) check.Result {
	return check.Result{Proxy: map[string]any{
		"name": name, "type": "ss", "server": "1.2.3.4", "port": 8388,
		"cipher": "aes-256-gcm", "password": "p",
	}}
}

// cleanupAssertContains 断言文件存在且包含指定节点名。
func cleanupAssertContains(t *testing.T, path, want string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%s 缺失: %v", filepath.Base(path), err)
	}
	if !strings.Contains(string(data), want) {
		t.Fatalf("%s 应含 %q，实际内容: %q", filepath.Base(path), want, data)
	}
}

// cleanupPrefillOldFormats 在组目录预写六个旧格式文件（不写主产物）。
func cleanupPrefillOldFormats(t *testing.T, groupDir string) {
	t.Helper()
	if err := os.MkdirAll(groupDir, 0o755); err != nil {
		t.Fatalf("创建组目录失败: %v", err)
	}
	for _, tgt := range multiFormatTargets {
		if err := os.WriteFile(filepath.Join(groupDir, tgt.file), []byte("old"), 0o644); err != nil {
			t.Fatalf("预写旧格式 %s 失败: %v", tgt.file, err)
		}
	}
}

// cleanupAssertSixFormatsAbsent 断言六个目标文件均不存在。
func cleanupAssertSixFormatsAbsent(t *testing.T, groupDir string) {
	t.Helper()
	for _, tgt := range multiFormatTargets {
		path := filepath.Join(groupDir, tgt.file)
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("%s 不应存在，stat err=%v", tgt.file, err)
		}
	}
}

// TestSaveGroupUndeletableStaleFormatKeepsFreshFive 锁住逐目标清理归属：
// surge.conf 被非空目录占住而删不掉时，其余五份新格式与主产物必须是新代内容。
func TestSaveGroupUndeletableStaleFormatKeepsFreshFive(t *testing.T) {
	outDir := saveGroupTestEnv(t)
	grp := config.ResolvedGroupConfig{Name: "cleanup-undeletable", RulePreset: config.RulePresetDirectPure}
	groupDir := filepath.Join(outDir, "groups", grp.Name)

	SaveGroup(grp, []check.Result{cleanupSSNode("old-ss")}, nil)

	surgePath := filepath.Join(groupDir, "surge.conf")
	if err := os.Remove(surgePath); err != nil {
		t.Fatalf("移除首轮 surge.conf 失败: %v", err)
	}
	if err := os.Mkdir(surgePath, 0o755); err != nil {
		t.Fatalf("创建占位目录失败: %v", err)
	}
	if err := os.WriteFile(filepath.Join(surgePath, "keep"), []byte("keep"), 0o644); err != nil {
		t.Fatalf("写入占位目录内容失败: %v", err)
	}

	SaveGroup(grp, []check.Result{cleanupSSNode("new-ss")}, nil)

	for _, name := range []string{"all.yaml", "mihomo.yaml"} {
		cleanupAssertContains(t, filepath.Join(groupDir, name), "new-ss")
	}
	for _, tgt := range multiFormatTargets {
		if tgt.file == "surge.conf" {
			continue
		}
		cleanupAssertContains(t, filepath.Join(groupDir, tgt.file), "new-ss")
	}
	info, err := os.Stat(surgePath)
	if err != nil {
		t.Fatalf("surge.conf 占位目录不应被删除: %v", err)
	}
	if !info.IsDir() {
		t.Fatalf("surge.conf 应仍是原来的非空目录，实际不是目录")
	}
	keep, err := os.ReadFile(filepath.Join(surgePath, "keep"))
	if err != nil || string(keep) != "keep" {
		t.Fatalf("占位目录内的 keep 应原样保留，got=%q err=%v", keep, err)
	}
}

// TestSaveGroupEmptyGenerationRemovesSixFormats 锁住空代清理：
// 新组无主产物时，SaveGroup(nil) 写出空代主产物并逐目标删除六个旧格式。
func TestSaveGroupEmptyGenerationRemovesSixFormats(t *testing.T) {
	outDir := saveGroupTestEnv(t)
	grp := config.ResolvedGroupConfig{Name: "cleanup-empty", RulePreset: config.RulePresetDirectPure}
	groupDir := filepath.Join(outDir, "groups", grp.Name)
	cleanupPrefillOldFormats(t, groupDir)

	SaveGroup(grp, nil, nil)

	for _, name := range []string{"all.yaml", "mihomo.yaml"} {
		if got := readProxies(t, filepath.Join(groupDir, name)); len(got) != 0 {
			t.Fatalf("%s 应按空代写入，实际 proxies=%v", name, got)
		}
	}
	cleanupAssertSixFormatsAbsent(t, groupDir)
}

// TestSaveGroupAllBadPortsRemovesSixFormats 锁住全坏端口清理：
// 唯一 alive 节点端口非法时，主产物按空代写入，六个旧格式逐目标删除。
func TestSaveGroupAllBadPortsRemovesSixFormats(t *testing.T) {
	outDir := saveGroupTestEnv(t)
	grp := config.ResolvedGroupConfig{Name: "cleanup-bad-port", RulePreset: config.RulePresetDirectPure}
	groupDir := filepath.Join(outDir, "groups", grp.Name)
	cleanupPrefillOldFormats(t, groupDir)

	badPort := check.Result{Proxy: map[string]any{
		"name": "bad-port", "type": "ss", "server": "1.2.3.4", "port": 0,
		"cipher": "aes-256-gcm", "password": "p",
	}}
	SaveGroup(grp, []check.Result{badPort}, nil)

	for _, name := range []string{"all.yaml", "mihomo.yaml"} {
		if got := readProxies(t, filepath.Join(groupDir, name)); len(got) != 0 {
			t.Fatalf("%s 应按空代写入，实际 proxies=%v", name, got)
		}
	}
	cleanupAssertSixFormatsAbsent(t, groupDir)
}
