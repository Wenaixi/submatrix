package save

import (
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
	"github.com/Wenaixi/submatrix/converter/model"
	"github.com/Wenaixi/submatrix/converter/producer"
	"github.com/Wenaixi/submatrix/utils"
)

// r6Proxies 是最小可用的 ss 节点集，六格式都能转出非空内容。
func r6Proxies() []map[string]any {
	return []map[string]any{{
		"name": "r6-node", "type": "ss", "server": "1.2.3.4", "port": 8388,
		"cipher": "aes-256-gcm", "password": "p",
	}}
}

// withArtifactWriters 临时替换成对写盘的注入点，测试结束还原。
func withArtifactWriters(t *testing.T, artifact func(string, []byte) bool, atomic func(string, []byte) bool) {
	t.Helper()
	origArtifact, origAtomic := writeGroupArtifact, writeGroupArtifactAtomic
	t.Cleanup(func() {
		writeGroupArtifact = origArtifact
		writeGroupArtifactAtomic = origAtomic
	})
	writeGroupArtifact = artifact
	writeGroupArtifactAtomic = atomic
}

// TestR6WriteGroupYAMLRetryMihomoAfterFailedRollback 覆盖半代修复：
// mihomo 首次写失败、回滚 all 也失败时，重试写 mihomo 成功即视为新代成功，
// 不能留下「新 all + 旧 mihomo」而返回成功路径以外的东西。
func TestR6WriteGroupYAMLRetryMihomoAfterFailedRollback(t *testing.T) {
	outDir := saveGroupTestEnv(t)
	grp := config.ResolvedGroupConfig{Name: "r6-half-retry", RulePreset: config.RulePresetDirectPure}
	groupDir := filepath.Join(outDir, "groups", grp.Name)
	if err := os.MkdirAll(groupDir, 0755); err != nil {
		t.Fatal(err)
	}
	allPath := filepath.Join(groupDir, "all.yaml")
	mihomoPath := filepath.Join(groupDir, "mihomo.yaml")
	old := []byte("proxies:\n  - name: old\n")
	if err := os.WriteFile(allPath, old, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mihomoPath, old, 0644); err != nil {
		t.Fatal(err)
	}

	origArtifact := writeGroupArtifact
	mihomoCalls := 0
	withArtifactWriters(t,
		func(path string, data []byte) bool {
			if path == mihomoPath {
				mihomoCalls++
				if mihomoCalls == 1 {
					return false
				}
			}
			return origArtifact(path, data)
		},
		func(string, []byte) bool { return false },
	)

	if !writeGroupYAML(grp, r6Proxies()) {
		t.Fatal("回滚失败但重试 mihomo 成功时应返回 true（all/mihomo 已同为新代）")
	}
	for _, path := range []string{allPath, mihomoPath} {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("%s 缺失: %v", filepath.Base(path), err)
		}
		if !strings.Contains(string(data), "r6-node") {
			t.Fatalf("%s 应为新代内容，got %q", filepath.Base(path), data)
		}
	}
}

// TestR6WriteGroupYAMLDeletesNewAllWhenUnrecoverable：mihomo 两次写失败且回滚失败时，
// 删除新 all，留下旧 mihomo（下一轮由「仅 mihomo」分支自愈），返回 false。
func TestR6WriteGroupYAMLDeletesNewAllWhenUnrecoverable(t *testing.T) {
	outDir := saveGroupTestEnv(t)
	grp := config.ResolvedGroupConfig{Name: "r6-half-delete", RulePreset: config.RulePresetDirectPure}
	groupDir := filepath.Join(outDir, "groups", grp.Name)
	if err := os.MkdirAll(groupDir, 0755); err != nil {
		t.Fatal(err)
	}
	allPath := filepath.Join(groupDir, "all.yaml")
	mihomoPath := filepath.Join(groupDir, "mihomo.yaml")
	old := []byte("proxies:\n  - name: old\n")
	if err := os.WriteFile(allPath, old, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mihomoPath, old, 0644); err != nil {
		t.Fatal(err)
	}

	withArtifactWriters(t,
		func(path string, data []byte) bool {
			if path == mihomoPath {
				return false
			}
			return writeGroupFile(path, data)
		},
		func(string, []byte) bool { return false },
	)

	if writeGroupYAML(grp, r6Proxies()) {
		t.Fatal("all/mihomo 无法回到同一代时应返回 false")
	}
	if _, err := os.Stat(allPath); !os.IsNotExist(err) {
		t.Fatalf("新 all 应被删除以便下一轮自愈，stat err=%v", err)
	}
	if data, err := os.ReadFile(mihomoPath); err != nil || !strings.Contains(string(data), "old") {
		t.Fatalf("旧 mihomo 应保留，got %q err=%v", data, err)
	}
}

// TestR6WriteGroupYAMLRollbackKeepsOldGeneration：回滚成功时磁盘保持旧代。
func TestR6WriteGroupYAMLRollbackKeepsOldGeneration(t *testing.T) {
	outDir := saveGroupTestEnv(t)
	grp := config.ResolvedGroupConfig{Name: "r6-half-rollback", RulePreset: config.RulePresetDirectPure}
	groupDir := filepath.Join(outDir, "groups", grp.Name)
	if err := os.MkdirAll(groupDir, 0755); err != nil {
		t.Fatal(err)
	}
	allPath := filepath.Join(groupDir, "all.yaml")
	mihomoPath := filepath.Join(groupDir, "mihomo.yaml")
	old := []byte("proxies:\n  - name: old\n")
	if err := os.WriteFile(allPath, old, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mihomoPath, old, 0644); err != nil {
		t.Fatal(err)
	}

	withArtifactWriters(t,
		func(path string, data []byte) bool {
			if path == mihomoPath {
				return false
			}
			return writeGroupFile(path, data)
		},
		writeGroupFileAtomic,
	)

	if writeGroupYAML(grp, r6Proxies()) {
		t.Fatal("mihomo 写失败且回滚成功时应返回 false")
	}
	if data, _ := os.ReadFile(allPath); !strings.Contains(string(data), "old") {
		t.Fatalf("all.yaml 应回滚为旧代，got %q", data)
	}
}

// TestR6MultiFormatFailedTargetKeepsOtherFive：某格式转换失败但旧文件可删时，
// 其余五个新文件必须保留，整体不得判为不同代。
func TestR6MultiFormatFailedTargetKeepsOtherFive(t *testing.T) {
	dir := t.TempDir()
	grp := config.ResolvedGroupConfig{Name: "r6-mf-keep"}
	for _, tgt := range multiFormatTargets {
		if err := os.WriteFile(filepath.Join(dir, tgt.file), []byte("old"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	orig := produceForTarget
	t.Cleanup(func() { produceForTarget = orig })
	produceForTarget = func(ps []model.Proxy, target string, opts producer.Options) ([]byte, error) {
		if target == "surge" {
			return nil, errors.New("boom")
		}
		return orig(ps, target, opts)
	}

	if !writeGroupMultiFormat(dir, grp, r6Proxies()) {
		t.Fatal("失败目标的旧文件已删成功时不应整体判为不同代")
	}
	if _, err := os.Stat(filepath.Join(dir, "surge.conf")); !os.IsNotExist(err) {
		t.Fatalf("surge.conf 旧产物应被删除，stat err=%v", err)
	}
	for _, tgt := range multiFormatTargets {
		if tgt.target == "surge" {
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, tgt.file)); err != nil {
			t.Fatalf("%s 应保留: %v", tgt.file, err)
		}
	}
}

// TestR6MultiFormatUndeletableOldTargetReturnsFalse：旧产物删不掉时整体判为不同代。
// 用非空目录占住目标路径，os.Remove 必然失败（不依赖权限设置）。
func TestR6MultiFormatUndeletableOldTargetReturnsFalse(t *testing.T) {
	dir := t.TempDir()
	grp := config.ResolvedGroupConfig{Name: "r6-mf-stuck"}
	stuck := filepath.Join(dir, "surge.conf")
	if err := os.MkdirAll(stuck, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stuck, "keep"), []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	orig := produceForTarget
	t.Cleanup(func() { produceForTarget = orig })
	produceForTarget = func(ps []model.Proxy, target string, opts producer.Options) ([]byte, error) {
		if target == "surge" {
			return nil, errors.New("boom")
		}
		return orig(ps, target, opts)
	}

	if writeGroupMultiFormat(dir, grp, r6Proxies()) {
		t.Fatal("旧产物删不掉时必须返回 false")
	}
}

// TestR6HistoryScoreDelegatesToUtils：save 的排序分与 utils 唯一口径一致，
// 字符串按数值解析、NaN/Inf 不参与比较。
func TestR6HistoryScoreDelegatesToUtils(t *testing.T) {
	cases := []struct {
		v    any
		want int
	}{
		{int(3), 3},
		{uint64(9), 9},
		{float64(4), 4},
		{"12", 12},
		{"12.5", 0},
		{math.NaN(), 0},
		{math.Inf(1), 0},
		{nil, 0},
	}
	for _, tc := range cases {
		want, _ := utils.NormalizeHistoryScore(tc.v)
		if want != tc.want {
			t.Fatalf("utils.NormalizeHistoryScore(%#v)=%d，用例期望 %d", tc.v, want, tc.want)
		}
		if got := historyScoreOf(map[string]any{"history_score": tc.v}); got != float64(tc.want) {
			t.Errorf("historyScoreOf(%#v)=%v，want %v", tc.v, got, tc.want)
		}
	}
	// NaN 节点不能把排序打乱：分数相同的保持稳定顺序。
	pool := []map[string]any{
		{"history_score": math.NaN(), "name": "nan"},
		{"history_score": "5", "name": "str"},
		{"history_score": 5, "name": "int"},
	}
	sortHistoryByScoreDesc(pool)
	if pool[2]["name"] != "nan" {
		t.Fatalf("NaN 应归 0 分排最后，got %v", pool)
	}
}
