package save

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/Wenaixi/submatrix/check"
	"github.com/Wenaixi/submatrix/config"
)

// r5Node 构造一个最小可用的 ss 节点，只用于驱动落盘路径。
func r5Node(name string) check.Result {
	return check.Result{Proxy: map[string]any{
		"name": name, "type": "ss", "server": "1.2.3.4", "port": 8388,
		"cipher": "aes-256-gcm", "password": "p",
	}}
}

// R5-01：check 层把 index 占位符直接贴在上一段尾部（不插分隔符），
// 所以占位符在结尾时左侧分隔符属于节点名本身，不得裁掉。
func TestR5IndexPlaceholderAtEndKeepsRawNameTrailingSeparator(t *testing.T) {
	ph := config.NameIndexPlaceholder
	nodes := []map[string]any{
		{"name": "HK|" + ph},
		{"name": "HK|" + ph},
	}
	resolveIndexPlaceholders(nodes, "|")
	if got := nodes[0]["name"]; got != "HK|" {
		t.Fatalf("占位符在结尾时左侧分隔符属于原文，不得裁掉：got=%q", got)
	}
	if got := nodes[1]["name"]; got != "HK|-1" {
		t.Fatalf("第二节点应填入序号：got=%q", got)
	}
	seen := map[string]bool{}
	for _, n := range nodes {
		name, _ := n["name"].(string)
		if seen[name] {
			t.Fatalf("整组不得出现重名：%q", name)
		}
		seen[name] = true
	}
}

// R5-02：成对写盘的反方向。mihomo 写失败时 all 已经落盘，
// 必须回滚 all，否则磁盘上是「新 all + 旧 mihomo」跨代组合，
// 而 sixInSync 仍为 true，六格式也留在旧代。
func TestR5MihomoWriteFailureRollsBackAll(t *testing.T) {
	outDir := saveGroupTestEnv(t)
	grp := config.ResolvedGroupConfig{Name: "r5-pair", RulePreset: config.RulePresetDirectPure}
	groupDir := filepath.Join(outDir, "groups", grp.Name)
	SaveGroup(grp, []check.Result{r5Node("old")}, nil)

	allPath := filepath.Join(groupDir, "all.yaml")
	oldAll, err := os.ReadFile(allPath)
	if err != nil {
		t.Fatal(err)
	}

	// 用同名目录占住 mihomo.yaml：writeGroupFile 的 rename 必然失败。
	mihomoPath := filepath.Join(groupDir, "mihomo.yaml")
	if err := os.Remove(mihomoPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(mihomoPath, 0o755); err != nil {
		t.Fatal(err)
	}

	SaveGroup(grp, []check.Result{r5Node("new")}, nil)

	got, err := os.ReadFile(allPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(oldAll) {
		t.Fatalf("mihomo 写失败时必须回滚 all.yaml，旧=%q 新=%q", oldAll, got)
	}
}

// R5-03：单个目标写入失败时不得只 continue。失败目标要删旧，整体返回 false，
// 否则调用方按 wrote=true 误判六格式与主产物同代。
// 这里用同名目录占住 surge.conf：rename 必失败，随后 os.Remove 能删掉空目录，
// 等价于「失败目标的旧产物不再分发」。
func TestR5MultiFormatFailedTargetRemovedKeepsOtherFive(t *testing.T) {
	dir := t.TempDir()
	grp := config.ResolvedGroupConfig{Name: "r5-mf"}
	node := map[string]any{
		"name": "ss-1", "type": "ss", "server": "1.2.3.4", "port": 8388,
		"cipher": "aes-256-gcm", "password": "p",
	}
	if !writeGroupMultiFormat(dir, grp, []map[string]any{node}) {
		t.Fatal("首轮六格式应全部写入成功")
	}
	surgePath := filepath.Join(dir, "surge.conf")
	if err := os.Remove(surgePath); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(surgePath, 0o755); err != nil {
		t.Fatal(err)
	}

	// R6：只有「旧文件可能仍在」才算跨代。这里写入失败但占位目录被删成功，
	// 因此其余五个新文件必须保留，整体按同代处理。
	if !writeGroupMultiFormat(dir, grp, []map[string]any{node}) {
		t.Fatal("失败目标的旧产物已删成功时不应整体返回 false")
	}
	if _, err := os.Stat(surgePath); !os.IsNotExist(err) {
		t.Fatalf("失败目标不得保留旧产物，stat err=%v", err)
	}
	for _, f := range []string{"loon.conf", "qx.conf", "singbox.json", "stash.yaml", "egern.yaml"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Errorf("其余五个新产物应保留，%s: %v", f, err)
		}
	}
}

// R5-05：读旧 all 失败（权限错误）不能被当成「没有旧文件」。
// 否则会覆盖 all，再在 mihomo 失败时删掉它，永久丢失一份仍可能可用的产物。
func TestR5PairReadErrorKeepsBothUntouched(t *testing.T) {
	outDir := saveGroupTestEnv(t)
	grp := config.ResolvedGroupConfig{Name: "r5-readerr", RulePreset: config.RulePresetDirectPure}
	groupDir := filepath.Join(outDir, "groups", grp.Name)
	SaveGroup(grp, []check.Result{r5Node("old")}, nil)

	allPath := filepath.Join(groupDir, "all.yaml")
	mihomoPath := filepath.Join(groupDir, "mihomo.yaml")
	oldAll, err := os.ReadFile(allPath)
	if err != nil {
		t.Fatal(err)
	}
	oldMihomo, err := os.ReadFile(mihomoPath)
	if err != nil {
		t.Fatal(err)
	}

	// 替身：文件仍在，只是读失败（真实权限错误难以跨平台构造）。
	orig := readGroupArtifact
	readGroupArtifact = func(string) ([]byte, error) { return nil, os.ErrPermission }
	defer func() { readGroupArtifact = orig }()

	SaveGroup(grp, []check.Result{r5Node("new")}, nil)

	gotAll, err := os.ReadFile(allPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gotAll, oldAll) {
		t.Fatalf("读旧 all 失败时不得覆盖 all，旧=%q 新=%q", oldAll, gotAll)
	}
	gotMihomo, err := os.ReadFile(mihomoPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gotMihomo, oldMihomo) {
		t.Fatalf("读旧 all 失败时不得写 mihomo，旧=%q 新=%q", oldMihomo, gotMihomo)
	}
}

// R5-06：某平台本轮无节点、旧产物又删不掉时，旧文件仍在分发，
// 函数不得因其它格式写成功而返回 true。
func TestR5MultiFormatUndeletableStaleTargetForcesFalse(t *testing.T) {
	dir := t.TempDir()
	grp := config.ResolvedGroupConfig{Name: "r5-mf-undeletable"}

	// 非空目录占住 surge.conf：rename 失败，os.Remove 也删不掉。
	surgePath := filepath.Join(dir, "surge.conf")
	if err := os.Mkdir(surgePath, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(surgePath, "keep"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	// tuic：surge 白名单全空，走 len(data)==0 分支；sing-box / stash 仍能产出。
	tuic := map[string]any{
		"name": "tuic-1", "type": "tuic", "server": "5.6.7.8", "port": 443,
		"uuid": "11111111-2222-3333-4444-555555555555", "password": "p",
	}
	if writeGroupMultiFormat(dir, grp, []map[string]any{tuic}) {
		t.Fatal("旧产物无法删除时必须判为不同代并返回 false")
	}
	if _, err := os.Stat(filepath.Join(dir, "singbox.json")); err != nil {
		t.Errorf("其余格式应照常写入: %v", err)
	}
}

// R5-07：SaveGroup 层面验证 sixInSync。一个目标写失败时，
// 其余五个已成功写入的文件也必须被整体判为不同代并删除。
func TestR5SixFormatsKeptWhenFailedTargetRemovable(t *testing.T) {
	outDir := saveGroupTestEnv(t)
	grp := config.ResolvedGroupConfig{Name: "r5-sync", RulePreset: config.RulePresetDirectPure}
	groupDir := filepath.Join(outDir, "groups", grp.Name)
	SaveGroup(grp, []check.Result{r5Node("old")}, nil)

	surgePath := filepath.Join(groupDir, "surge.conf")
	if err := os.Remove(surgePath); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(surgePath, 0o755); err != nil {
		t.Fatal(err)
	}

	SaveGroup(grp, []check.Result{r5Node("new")}, nil)

	// R6：失败目标的旧产物已删成功，其余五个新产物不能被连带删除。
	if _, err := os.Stat(surgePath); !os.IsNotExist(err) {
		t.Errorf("失败目标的旧产物应被删除，stat err=%v", err)
	}
	for _, f := range []string{"loon.conf", "qx.conf", "singbox.json", "stash.yaml", "egern.yaml"} {
		if _, err := os.Stat(filepath.Join(groupDir, f)); err != nil {
			t.Errorf("其余五个新产物应保留，%s: %v", f, err)
		}
	}
}
