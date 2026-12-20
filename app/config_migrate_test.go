package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goccy/go-yaml"
)

// 组名/后缀迁移的核心契约：
//   - display-name 值原样搬到 remark，缩进与行尾注释保留
//   - tag 值原样搬到 suffix
//   - append-original-name / tag-ip-type 整行连同专属注释删除
//   - 幂等：再次运行不再产生变更
//   - CRLF 文件不会因迁移而混入 LF 行尾

const legacyConfig = `api-key: k
groups:
- name: free-a
  enabled: true
  display-name: 公网免费 A 组    # 显示名称
  tag: 免费A                    # 节点标签后缀
  urls:
  - https://example.com/sub
- name: mtf
  display-name: MTF 组
  tag: MTF
  urls:
  - https://example.com/mtf
`

func TestRenameKeyLineDisplayNameToRemark(t *testing.T) {
	out, changed := renameKeyLine(legacyConfig, "display-name", "remark")
	if !changed {
		t.Fatal("应发生改写")
	}
	if strings.Contains(out, "display-name:") {
		t.Errorf("旧键 display-name 应全部消失:\n%s", out)
	}
	// 值（含行尾注释）必须原样保留
	if !strings.Contains(out, "  remark: 公网免费 A 组    # 显示名称") {
		t.Errorf("remark 行未按预期保留值与注释:\n%s", out)
	}
	if !strings.Contains(out, "  remark: MTF 组") {
		t.Errorf("第二组的 remark 缺失:\n%s", out)
	}
}

func TestRenameKeyLineTagToSuffix(t *testing.T) {
	out, changed := renameKeyLine(legacyConfig, "tag", "suffix")
	if !changed {
		t.Fatal("应发生改写")
	}
	if strings.Contains(out, "  tag:") {
		t.Errorf("旧键 tag 应全部消失:\n%s", out)
	}
	if !strings.Contains(out, "suffix: 免费A") || !strings.Contains(out, "suffix: MTF") {
		t.Errorf("suffix 值未保留:\n%s", out)
	}
	// 不得误伤 enhanced-tag
	if strings.Contains(out, "enhanced-") {
		t.Errorf("不应出现 enhanced- 相关内容:\n%s", out)
	}
}

// 配置里旧键与新键并存时，迁移应删旧行而不是写出重复键。
func TestRenameKeyLineRemovesDuplicateKey(t *testing.T) {
	in := "groups:\n- name: g\n  tag: 旧值\n  suffix: 新值\n"
	out, changed := renameKeyLine(in, "tag", "suffix")
	if !changed {
		t.Fatal("应发生改写")
	}
	if strings.Count(out, "suffix:") != 1 {
		t.Errorf("suffix 键应恰好一个:\n%s", out)
	}
	if !strings.Contains(out, "suffix: 新值") {
		t.Errorf("应以已存在的新值为准:\n%s", out)
	}
}

// enhanced-tag 不能被 tag→suffix 迁移误改（前缀匹配必须带冒号）。
func TestRenameKeyLineDoesNotTouchEnhancedTag(t *testing.T) {
	in := "enhanced-tag: true\nnode-prefix: ''\n"
	out, changed := renameKeyLine(in, "tag", "suffix")
	if changed {
		t.Fatalf("不应发生改写，实际输出:\n%s", out)
	}
}

func TestDropKeyLineRemovesDeadFields(t *testing.T) {
	in := "list: x\n# 是否追加原始名\ntag-ip-type: false\nappend-original-name: true\nkeep: y\n"
	for _, key := range []string{"tag-ip-type", "append-original-name"} {
		out := dropKeyLine(in, key)
		if strings.Contains(out, key+":") {
			t.Errorf("%s 应被删除:\n%s", key, out)
		}
	}
	out := dropKeyLine(in, "tag-ip-type")
	if !strings.Contains(out, "list: x") || !strings.Contains(out, "keep: y") {
		t.Errorf("无关配置不得被删除:\n%s", out)
	}
}

// 键下方的注释属于下一个字段，删除死字段时不得连带删除。
func TestDropKeyLineKeepsFollowingComment(t *testing.T) {
	in := "tag-ip-type: false\n# 这是下一个字段的说明\nkeep: y\n"
	out := dropKeyLine(in, "tag-ip-type")
	if !strings.Contains(out, "# 这是下一个字段的说明") {
		t.Errorf("下方注释被误删:\n%s", out)
	}
}

// CRLF 配置迁移后该行仍是 CRLF，不能混入裸 LF。
func TestRenameKeyLinePreservesCRLF(t *testing.T) {
	in := "groups:\r\n- name: g\r\n  display-name: A 组\r\n  urls:\r\n  - u\r\n"
	out, changed := renameKeyLine(in, "display-name", "remark")
	if !changed {
		t.Fatal("应发生改写")
	}
	if !strings.Contains(out, "  remark: A 组\r\n") {
		t.Errorf("CRLF 行尾丢失:\n%q", out)
	}
}

// 迁移幂等：二次运行不再改写。
func TestRenameKeyLineIdempotent(t *testing.T) {
	out, _ := renameKeyLine(legacyConfig, "display-name", "remark")
	if again, changed := renameKeyLine(out, "display-name", "remark"); changed {
		t.Errorf("二次迁移不应再改动:\n%s", again)
	}
}

// TestQuoteYAMLScalarRoundTrip 固化 app-core-6：加引号后的标量必须能被 YAML
// 原样解析回输入值。反斜杠不转义时 `C:\new` 会被双引号语义解释成换行，
// 迁移静默改值且预检仍通过（不是语法错误）。
func TestQuoteYAMLScalarRoundTrip(t *testing.T) {
	cases := []string{
		`C:\new`,
		`a\b`,
		`path: C:\\Users\\x # 注释`,
		`say "hi"`,
		`混合 \ 与 " 引号`,
		"含真实换行\n的值",
		"含回车\r的值",
	}
	for _, in := range cases {
		doc := "v: " + quoteYAMLScalar(in)
		var probe map[string]string
		if err := yaml.Unmarshal([]byte(doc), &probe); err != nil {
			t.Errorf("输入 %q 生成的不是合法 YAML %q: %v", in, doc, err)
			continue
		}
		if got := probe["v"]; got != in {
			t.Errorf("往返被改值: 输入 %q → 文档 %q → 解析 %q", in, doc, got)
		}
	}
}

// TestRewriteSingboxBlockQuotesURL 固化 app-core-7 的写侧：
// URL 必须加引号，否则 `#` 之后被当注释截断。
func TestRewriteSingboxBlockQuotesURL(t *testing.T) {
	src := "keep: y\nsingbox-old:\n  version: \"1.11\"\n  json:\n    - https://a.example/x.json#frag\n  js:\n    - https://c.example/z.js\nother: z\n"
	cfg := singBoxConfigV1{
		Version: "1.11",
		JSON:    []string{"https://a.example/x.json#frag"},
		JS:      []string{"https://c.example/z.js"},
	}
	out := rewriteSingboxBlock(src, "singbox-old", "singbox-extra", cfg)

	var probe struct {
		Keep  string `yaml:"keep"`
		Other string `yaml:"other"`
		Extra struct {
			Version string `yaml:"version"`
			JSON    string `yaml:"json"`
			JS      string `yaml:"js"`
		} `yaml:"singbox-extra"`
	}
	if err := yaml.Unmarshal([]byte(out), &probe); err != nil {
		t.Fatalf("重写结果不是合法 YAML: %v\n%s", err, out)
	}
	if probe.Keep != "y" || probe.Other != "z" {
		t.Errorf("块外内容被破坏: %+v", probe)
	}
	if probe.Extra.JSON != cfg.JSON[0] {
		t.Errorf("json 被截断: %q want %q", probe.Extra.JSON, cfg.JSON[0])
	}
	if probe.Extra.JS != cfg.JS[0] {
		t.Errorf("js 被截断: %q want %q", probe.Extra.JS, cfg.JS[0])
	}
}

// TestMigrateSingboxOldMultiURLKeepsOriginal 固化 app-core-7 的迁移侧：
// 配置结构（config.SingBoxConfig）的 json/js 是单值 string，多地址既无法
// 无损迁入新键、迁成列表又会让整份配置加载失败，因此必须跳过迁移保留原文，
// 不得静默只留首项。
func TestMigrateSingboxOldMultiURLKeepsOriginal(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	src := "api-key: k\nsingbox-old:\n  version: \"1.10\"\n  json:\n    - https://a.example/x.json#frag\n    - https://b.example/y.json\n  js:\n    - https://c.example/z.js\n"
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	app := New("", "", path)
	if err := app.migrateConfig(); err != nil {
		t.Fatalf("migrateConfig: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var probe struct {
		Old struct {
			JSON []string `yaml:"json"`
			JS   []string `yaml:"js"`
		} `yaml:"singbox-old"`
		Extra any `yaml:"singbox-extra"`
	}
	if err := yaml.Unmarshal(raw, &probe); err != nil {
		t.Fatalf("迁移结果不是合法 YAML: %v\n%s", err, raw)
	}
	wantJSON := []string{"https://a.example/x.json#frag", "https://b.example/y.json"}
	if len(probe.Old.JSON) != len(wantJSON) {
		t.Fatalf("多地址配置被删减: got %v want %v", probe.Old.JSON, wantJSON)
	}
	for i := range wantJSON {
		if probe.Old.JSON[i] != wantJSON[i] {
			t.Errorf("json[%d] = %q, want %q（# 片段被截断？）", i, probe.Old.JSON[i], wantJSON[i])
		}
	}
	if len(probe.Old.JS) != 1 || probe.Old.JS[0] != "https://c.example/z.js" {
		t.Errorf("js 列表异常: %v", probe.Old.JS)
	}
	if probe.Extra != nil {
		t.Errorf("多地址时应跳过迁移，不得写出 singbox-extra: %v", probe.Extra)
	}
}
