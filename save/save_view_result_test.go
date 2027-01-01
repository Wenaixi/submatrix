package save

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Wenaixi/submatrix/check"
	"github.com/Wenaixi/submatrix/config"
)

// TestSaveGroupReportsNodesViewWriteFailure 锁定 nodes-view.json 的发布结果只反映本次写入：
// 目标被非空目录占住导致 writeGroupFile 失败时必须返回 false；正常目录写出成功返回 true。
func TestSaveGroupReportsNodesViewWriteFailure(t *testing.T) {
	outDir := saveGroupTestEnv(t)
	grp := config.ResolvedGroupConfig{Name: "view-result-fail", RulePreset: config.RulePresetDirectPure}
	groupDir := filepath.Join(outDir, "groups", grp.Name)
	viewPath := filepath.Join(groupDir, "nodes-view.json")
	if err := os.MkdirAll(viewPath, 0o755); err != nil {
		t.Fatalf("创建 nodes-view.json 占位目录失败: %v", err)
	}
	if err := os.WriteFile(filepath.Join(viewPath, "keep"), []byte("keep"), 0o644); err != nil {
		t.Fatalf("写入占位内容失败: %v", err)
	}

	if got := SaveGroup(grp, []check.Result{cleanupSSNode("view-fail-node")}, nil); got {
		t.Fatal("nodes-view.json 被非空目录占住，本次 writeGroupFile 失败，SaveGroup 应返回 false")
	}
	if _, err := os.Stat(filepath.Join(groupDir, "all.yaml")); err != nil {
		t.Fatalf("占位目录不应让 SaveGroup 提前退出：all.yaml 应已写出，err=%v", err)
	}

	okGrp := config.ResolvedGroupConfig{Name: "view-result-ok", RulePreset: config.RulePresetDirectPure}
	if got := SaveGroup(okGrp, []check.Result{cleanupSSNode("view-ok-node")}, nil); !got {
		t.Fatal("正常组目录下 nodes-view.json 应写出成功，SaveGroup 应返回 true")
	}
	okView := filepath.Join(outDir, "groups", okGrp.Name, "nodes-view.json")
	if info, err := os.Stat(okView); err != nil || info.IsDir() {
		t.Fatalf("正常组应生成 nodes-view.json 文件，err=%v", err)
	}
}
