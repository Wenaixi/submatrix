package save

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/check"
	"github.com/Wenaixi/submatrix/config"
)

// R4-01：节点名/密码/ws-path 里的 {{x}} 是真实节点数据，不是模板残留。
// 误报会让 buildGroupMihomoYAML 失败并降级成裸节点列表，策略组与规则全丢。
func TestR4NodeDataPlaceholderKeepsTemplate(t *testing.T) {
	outDir := saveGroupTestEnv(t)
	config.Mutate(func(c *config.Config) { c.PublicURL = "https://sub.example.com" })
	tpl := "proxy-providers:\n  ALL:\n    type: http\n    url: \"{{ProviderURL}}\"\n    path: all.yaml\n" +
		"proxy-groups:\n  - name: G1\n    type: select\n    use: [ALL]\n    proxies: [DIRECT]\nrules:\n  - MATCH,G1\n"
	if err := os.WriteFile(filepath.Join(outDir, "Mihomo-Rules-126.yaml"), []byte(tpl), 0o644); err != nil {
		t.Fatal(err)
	}
	grp := config.ResolvedGroupConfig{Name: "r4-node-ph", RulePreset: config.RulePresetProFull}
	SaveGroup(grp, []check.Result{{Proxy: map[string]any{
		"name": "node-{{x}}", "type": "http", "server": "1.1.1.1", "port": 80,
		"password": "p{{y}}", "ws-opts": map[string]any{"path": "/{{z}}"},
	}}}, nil)

	mih, err := os.ReadFile(filepath.Join(outDir, "groups", grp.Name, "mihomo.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(mih), "proxy-groups") || !strings.Contains(string(mih), "G1") {
		t.Fatalf("节点名含占位符时 mihomo 不应降级为裸节点列表:\n%s", mih)
	}
	if !strings.Contains(string(mih), "node-{{x}}") {
		t.Fatalf("节点名应原样保留:\n%s", mih)
	}
}

// R4-02：成对写盘。all 写失败（Windows 文件被占/rename 失败）时不得写 mihomo，
// 否则磁盘上是「旧 all + 新 mihomo」跨代组合。
func TestR4AllWriteFailureLeavesMihomoUntouched(t *testing.T) {
	outDir := saveGroupTestEnv(t)
	grp := config.ResolvedGroupConfig{Name: "r4-pair", RulePreset: config.RulePresetDirectPure}
	groupDir := filepath.Join(outDir, "groups", grp.Name)
	SaveGroup(grp, []check.Result{
		{Proxy: map[string]any{"name": "old", "type": "ss", "server": "1.2.3.4", "port": 8388, "cipher": "aes-256-gcm", "password": "p"}},
	}, nil)
	oldMihomo, err := os.ReadFile(filepath.Join(groupDir, "mihomo.yaml"))
	if err != nil {
		t.Fatal(err)
	}

	// 用同名目录占住 all.yaml：writeGroupFile 的 rename 必然失败。
	allPath := filepath.Join(groupDir, "all.yaml")
	if err := os.Remove(allPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(allPath, 0o755); err != nil {
		t.Fatal(err)
	}

	SaveGroup(grp, []check.Result{
		{Proxy: map[string]any{"name": "new", "type": "ss", "server": "5.6.7.8", "port": 8388, "cipher": "aes-256-gcm", "password": "p"}},
	}, nil)

	got, err := os.ReadFile(filepath.Join(groupDir, "mihomo.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(oldMihomo) {
		t.Fatalf("all 写失败时 mihomo 必须保持旧字节，旧=%q 新=%q", oldMihomo, got)
	}
}

// R4-03a：S1 主产物补建成功但六格式全失败时，s1Rebuilt 必须取真实返回值，
// 六格式按「主产物已本轮重写」删旧，而不是被误当成同代保留。
func TestR4S1RebuildMultiFormatFailureRemovesStale(t *testing.T) {
	outDir := saveGroupTestEnv(t)
	grp := config.ResolvedGroupConfig{Name: "r4-s1-mf-fail", RulePreset: config.RulePresetDirectPure}
	groupDir := filepath.Join(outDir, "groups", grp.Name)
	if err := os.MkdirAll(groupDir, 0o755); err != nil {
		t.Fatal(err)
	}
	oldAll := "proxies:\n  - {name: old, type: ss, server: 1.2.3.4, port: 8388, cipher: aes-256-gcm, password: p}\n"
	if err := os.WriteFile(filepath.Join(groupDir, "all.yaml"), []byte(oldAll), 0o644); err != nil {
		t.Fatal(err)
	}
	// 六个目标路径都是目录，writeGroupFileAtomic 的 rename 全部失败。
	for _, f := range multiFormatTargets {
		if err := os.Mkdir(filepath.Join(groupDir, f.file), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	SaveGroup(grp, nil, nil)

	if _, err := os.Stat(filepath.Join(groupDir, "mihomo.yaml")); err != nil {
		t.Fatalf("S1 应补建 mihomo.yaml: %v", err)
	}
	for _, f := range multiFormatTargets {
		if _, err := os.Stat(filepath.Join(groupDir, f.file)); !os.IsNotExist(err) {
			t.Errorf("六格式重写失败时旧 %s 应被删，stat err=%v", f.file, err)
		}
	}
}

// R4-03b：反方向。旧 all 不可解析、主产物保留旧代时，六格式不得凭本轮
// badPortCount 被删掉（同存同删）。
func TestR4OldAllUnparsableKeepsSixFiles(t *testing.T) {
	outDir := saveGroupTestEnv(t)
	grp := config.ResolvedGroupConfig{Name: "r4-oldall-bad", RulePreset: config.RulePresetDirectPure}
	groupDir := filepath.Join(outDir, "groups", grp.Name)
	if err := os.MkdirAll(groupDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(groupDir, "all.yaml"), []byte("proxies: [\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	surge := filepath.Join(groupDir, "surge.conf")
	if err := os.WriteFile(surge, []byte("stale = ss, 1.2.3.4, 8388\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	SaveGroup(grp, []check.Result{
		{Proxy: map[string]any{"name": "badport", "type": "ss", "server": "1.2.3.4", "port": 0, "cipher": "aes-256-gcm", "password": "p"}},
	}, nil)

	if _, err := os.Stat(surge); err != nil {
		t.Fatalf("主产物保留旧代时 surge.conf 应同存: %v", err)
	}
}

// R4-04：all 缺失而 mihomo 存在时，零可用轮不得用空集覆盖 mihomo；
// 对称补建 all.yaml，内容取自 mihomo 内联 proxies。
func TestR4MissingAllRebuildsFromMihomo(t *testing.T) {
	outDir := saveGroupTestEnv(t)
	grp := config.ResolvedGroupConfig{Name: "r4-only-mihomo", RulePreset: config.RulePresetDirectPure}
	groupDir := filepath.Join(outDir, "groups", grp.Name)
	SaveGroup(grp, []check.Result{
		{Proxy: map[string]any{"name": "keep-me", "type": "ss", "server": "1.2.3.4", "port": 8388, "cipher": "aes-256-gcm", "password": "p"}},
	}, nil)
	oldMihomo, err := os.ReadFile(filepath.Join(groupDir, "mihomo.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(groupDir, "all.yaml")); err != nil {
		t.Fatal(err)
	}

	SaveGroup(grp, nil, nil)

	got, err := os.ReadFile(filepath.Join(groupDir, "mihomo.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(oldMihomo) {
		t.Fatalf("仅 mihomo 的零可用轮不得覆盖 mihomo，旧=%q 新=%q", oldMihomo, got)
	}
	rebuilt := readProxies(t, filepath.Join(groupDir, "all.yaml"))
	if len(rebuilt) != 1 || !strings.Contains(strings.TrimSpace(rebuilt[0].(map[string]any)["name"].(string)), "keep-me") {
		t.Fatalf("all.yaml 应从 mihomo 内联节点重建，得到 %v", rebuilt)
	}
}

// R4-05：首节点裸名不得盲裁名字自带的首尾分隔符。
func TestR4IndexPlaceholderKeepsRawNameSeparators(t *testing.T) {
	ph := config.NameIndexPlaceholder
	nodes := []map[string]any{
		{"name": "|HK" + ph},
		{"name": "|HK" + ph},
	}
	resolveIndexPlaceholders(nodes, "|")
	if nodes[0]["name"] != "|HK" {
		t.Fatalf("首节点应保留 rawName 自带的首分隔符，got=%q", nodes[0]["name"])
	}
	if nodes[1]["name"] != "|HK-1" {
		t.Fatalf("第二节点应为 |HK-1，got=%q", nodes[1]["name"])
	}
	// index 在首位时，拼接确实会多插一个分隔符，此刻才允许裁掉那一个。
	first := []map[string]any{{"name": ph + "||HK"}}
	resolveIndexPlaceholders(first, "|")
	if first[0]["name"] != "|HK" {
		t.Fatalf("index 在首位应只裁掉拼接分隔符，got=%q", first[0]["name"])
	}
}
