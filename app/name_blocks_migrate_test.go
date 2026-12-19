package app

import (
	"reflect"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
	"github.com/goccy/go-yaml"
)

// 本文件固化旧命名字段 → name-blocks 的迁移契约：
//   - 四个旧字段按旧优先级换算成有序块列表
//   - 转换后旧键必须消失（否则配置里两套语义并存）
//   - 幂等：跑两遍结果不变
//   - 保留 CRLF 行尾

func TestNameBlocksForLegacy(t *testing.T) {
	cases := []struct {
		desc     string
		unify    bool
		enhanced bool
		prefix   string
		suffix   string
		want     []config.NameBlock
	}{
		{
			desc:     "增强角标 + 前缀 + 后缀",
			enhanced: true, prefix: "专线|", suffix: "免费A",
			want: []config.NameBlock{
				{Type: config.NameBlockCustom, Text: "专线|"},
				{Type: config.NameBlockCountry},
				{Type: config.NameBlockCustom, Text: "免费A"},
			},
		},
		{
			desc:  "统一命名优先于增强角标",
			unify: true, enhanced: true,
			want: []config.NameBlock{
				{Type: config.NameBlockGroupName},
				{Type: config.NameBlockIndex},
			},
		},
		{
			desc: "全关 → 保持原始名",
			want: []config.NameBlock{{Type: config.NameBlockRawName}},
		},
		{
			desc:   "只有后缀",
			suffix: "来源B",
			want: []config.NameBlock{
				{Type: config.NameBlockRawName},
				{Type: config.NameBlockCustom, Text: "来源B"},
			},
		},
	}
	for _, c := range cases {
		got := nameBlocksForLegacy(c.unify, c.enhanced, c.prefix, c.suffix)
		if len(got) != len(c.want) {
			t.Errorf("%s: 块数量不符，期望 %+v，实际 %+v", c.desc, c.want, got)
			continue
		}
		for i := range c.want {
			if got[i] != c.want[i] {
				t.Errorf("%s: 第 %d 块不符，期望 %+v，实际 %+v", c.desc, i, c.want[i], got[i])
			}
		}
	}
}

// 全局与组内字段都要被转换，且旧键全部消失
func TestMigrateLegacyNameFieldsRewritesBothScopes(t *testing.T) {
	content := strings.Join([]string{
		"listen-port: 8199",
		"enhanced-tag: true",
		"node-prefix: 'Pro|'",
		"suffix: ''",
		"groups:",
		"  - name: mtf",
		"    urls:",
		"      - https://example.com/a.yaml",
		"    unify-name: true",
		"    node-prefix: ''",
		"    suffix: 免费A",
		"",
	}, "\n")

	out, changed := migrateLegacyNameFields(content)
	if !changed {
		t.Fatal("应检测到变化")
	}
	if strings.Contains(out, "unify-name:") ||
		strings.Contains(out, "node-prefix:") || strings.Contains(out, "suffix:") {
		t.Errorf("旧键应全部删除，实际:\n%s", out)
	}
	if !strings.Contains(out, "enhanced-tag: true") {
		t.Errorf("enhanced-tag 是活开关，迁移不应删除它，实际:\n%s", out)
	}
	if !strings.Contains(out, "name-blocks:") {
		t.Errorf("应生成 name-blocks 段，实际:\n%s", out)
	}

	// 全局块：前缀 custom → country（角标由保留的 enhanced-tag 作用到 country 块）
	var cfg config.Config
	if err := yaml.Unmarshal([]byte(out), &cfg); err != nil {
		t.Fatalf("迁移后 YAML 解析失败: %v\n%s", err, out)
	}
	if len(cfg.NameBlocks) != 2 {
		t.Fatalf("全局应有 2 个块，实际 %+v", cfg.NameBlocks)
	}
	if cfg.NameBlocks[0].Type != config.NameBlockCustom || cfg.NameBlocks[0].Text != "Pro|" {
		t.Errorf("全局首块应是前缀 custom，实际 %+v", cfg.NameBlocks[0])
	}
	if cfg.NameBlocks[1].Type != config.NameBlockCountry {
		t.Errorf("全局第二块应是 country，实际 %+v", cfg.NameBlocks[1])
	}
	if !cfg.EnhancedTag {
		t.Error("enhanced-tag: true 应在迁移后保留并生效")
	}

	// 组块：groupName → index → custom(免费A)
	if len(cfg.Groups) != 1 {
		t.Fatalf("应有 1 个组，实际 %d", len(cfg.Groups))
	}
	g := cfg.Groups[0]
	if len(g.NameBlocks) != 3 {
		t.Fatalf("组应有 3 个块，实际 %+v", g.NameBlocks)
	}
	if g.NameBlocks[0].Type != config.NameBlockGroupName || g.NameBlocks[1].Type != config.NameBlockIndex {
		t.Errorf("组前两块应是 groupName+index，实际 %+v", g.NameBlocks[:2])
	}
	if g.NameBlocks[2].Type != config.NameBlockCustom || g.NameBlocks[2].Text != "免费A" {
		t.Errorf("组末块应是 custom(免费A)，实际 %+v", g.NameBlocks[2])
	}
}

// 幂等：迁移过的配置再跑一次不应再变化，也不能重复插入 name-blocks
func TestMigrateLegacyNameFieldsIsIdempotent(t *testing.T) {
	content := strings.Join([]string{
		"enhanced-tag: true",
		"suffix: 免费A",
		"",
	}, "\n")

	out1, changed := migrateLegacyNameFields(content)
	if !changed {
		t.Fatal("首次迁移应发生变化")
	}
	out2, changed := migrateLegacyNameFields(out1)
	if changed {
		t.Errorf("二次迁移不应再变化，实际:\n%s", out2)
	}
	if strings.Count(out2, "name-blocks:") != 1 {
		t.Errorf("name-blocks 不应重复插入，实际:\n%s", out2)
	}
}

// CRLF 文件迁移后必须仍然是 CRLF，不能出现混合行尾
func TestMigrateLegacyNameFieldsKeepsCRLF(t *testing.T) {
	content := "enhanced-tag: true\r\nsuffix: 免费A\r\n"
	out, changed := migrateLegacyNameFields(content)
	if !changed {
		t.Fatal("应检测到变化")
	}
	if strings.Contains(out, "\n") && !strings.Contains(out, "\r\n") {
		t.Errorf("CRLF 文件迁移后丢了行尾，实际 %q", out)
	}
	// 每一行都应以 \r\n 结尾（最后一行允许没有换行）
	for _, line := range strings.Split(strings.TrimSuffix(out, "\r\n"), "\r\n") {
		if strings.Contains(line, "\r") {
			t.Errorf("行内残留裸 \\r：%q", line)
		}
	}
	// 重新解析，确认 \r 没把值粘坏
	var cfg config.Config
	if err := yaml.Unmarshal([]byte(out), &cfg); err != nil {
		t.Fatalf("CRLF 迁移结果解析失败: %v\n%q", err, out)
	}
	if cfg.NameBlocks[0].Type != config.NameBlockCountry {
		t.Errorf("CRLF 下块列表解析错误，实际 %+v", cfg.NameBlocks)
	}
}

// 已有 name-blocks 的配置只清理残留旧键，不覆盖既有块列表
func TestMigrateLegacyNameFieldsKeepsExistingBlocks(t *testing.T) {
	content := strings.Join([]string{
		"name-blocks:",
		"  - { type: country }",
		"suffix: 残留",
		"",
	}, "\n")

	out, changed := migrateLegacyNameFields(content)
	if !changed {
		t.Fatal("应清理残留旧键")
	}
	if strings.Contains(out, "suffix:") {
		t.Errorf("残留旧键应被删除，实际:\n%s", out)
	}
	if strings.Count(out, "name-blocks:") != 1 {
		t.Errorf("不应重复插入 name-blocks，实际:\n%s", out)
	}
	var cfg config.Config
	if err := yaml.Unmarshal([]byte(out), &cfg); err != nil {
		t.Fatalf("解析失败: %v\n%s", err, out)
	}
	if len(cfg.NameBlocks) != 1 || cfg.NameBlocks[0].Type != config.NameBlockCountry {
		t.Errorf("既有块列表不应被覆盖，实际 %+v", cfg.NameBlocks)
	}
}

// hasAnyLegacyNameKey 不能把 name-blocks 内部的列表项误判成旧键
func TestHasAnyLegacyNameKey(t *testing.T) {
	already := "name-blocks:\n  - type: country\n  - type: index\n"
	if hasAnyLegacyNameKey(already) {
		t.Error("已迁移的配置不应被判为有旧键")
	}
	legacy := "suffix: 残留\n"
	if !hasAnyLegacyNameKey(legacy) {
		t.Error("应识别出旧键")
	}
	if hasAnyLegacyNameKey("enhanced-tag: true\n") {
		t.Error("enhanced-tag 现在是活字段，不应被判为需要清理的旧键")
	}
}

// 迁移组级旧字段时必须解析全局 enhanced-tag 的继承：
// 组里 enhanced-tag 为 null 或缺省 → 继承全局（true 时 blocks 必须含 country，否则角标丢）；
// 组里显式 false → 覆盖全局，不产 country（旧 switch 走 rawName 分支）。
func TestMigrateLegacyNameFieldsInheritsGlobalEnhancedTag(t *testing.T) {
	content := strings.Join([]string{
		"enhanced-tag: true",
		"groups:",
		"  - name: inherit-null",
		"    urls: [https://example.com/a.yaml]",
		"    enhanced-tag: null",
		"    suffix: 测试",
		"  - name: inherit-omitted",
		"    urls: [https://example.com/b.yaml]",
		"    suffix: 忽略",
		"  - name: override-false",
		"    urls: [https://example.com/c.yaml]",
		"    enhanced-tag: false",
		"    suffix: 备用",
		"",
	}, "\n")
	out, changed := migrateLegacyNameFields(content)
	if !changed {
		t.Fatal("应检测到旧字段迁移")
	}
	var cfg config.Config
	if err := yaml.Unmarshal([]byte(out), &cfg); err != nil {
		t.Fatalf("迁移后解析失败: %v\n%s", err, out)
	}
	if len(cfg.Groups) != 3 {
		t.Fatalf("组数 = %d, want 3", len(cfg.Groups))
	}
	typesOf := func(blocks []config.NameBlock) []string {
		out := make([]string, 0, len(blocks))
		for _, b := range blocks {
			out = append(out, b.Type)
		}
		return out
	}
	if got, want := typesOf(cfg.Groups[0].NameBlocks), []string{config.NameBlockCountry, config.NameBlockCustom}; !reflect.DeepEqual(got, want) {
		t.Errorf("inherit-null 块 = %v, want %v（应继承全局 enhanced-tag）", got, want)
	}
	if got, want := typesOf(cfg.Groups[1].NameBlocks), []string{config.NameBlockCountry, config.NameBlockCustom}; !reflect.DeepEqual(got, want) {
		t.Errorf("inherit-omitted 块 = %v, want %v（缺省应继承全局）", got, want)
	}
	if got, want := typesOf(cfg.Groups[2].NameBlocks), []string{config.NameBlockRawName, config.NameBlockCustom}; !reflect.DeepEqual(got, want) {
		t.Errorf("override-false 块 = %v, want %v（显式 false 不应继承）", got, want)
	}
}
