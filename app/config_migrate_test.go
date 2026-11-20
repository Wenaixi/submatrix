package app

import (
	"strings"
	"testing"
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
