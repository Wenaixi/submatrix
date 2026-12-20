package app

import (
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
	"github.com/goccy/go-yaml"
)

// TestReplaceTopLevelSectionKeepsComments 固化「保存分组不丢注释」的契约。
//
// 背景：原实现 yaml.Unmarshal 整份文件再 Marshal 写回，实测注释全部消失
// （124 字节样本变 48 字节）。用户在 WebUI 点一次启用/禁用组就会触发，
// 而 config.yaml 的注释本身就是这个项目的配置文档。
func TestReplaceTopLevelSectionKeepsComments(t *testing.T) {
	const src = `# 顶层说明：这是配置文档
api-key: 'secret-key'

# 分组配置说明（这一段是给 groups 的）
groups:
  - name: old
    # 组内注释
    remark: 旧组
    urls:
      - https://example.com/a.yaml

# listen-port 的说明（属于下一个键）
listen-port: ':8199'

# 末尾注释
`

	block := `groups:
- name: new
  remark: 新组
  urls:
  - https://example.com/b.yaml`

	out := replaceTopLevelSection(src, "groups", block)

	// 所有非 groups 段的注释必须原样保留
	for _, want := range []string{
		"# 顶层说明：这是配置文档",
		"# listen-port 的说明（属于下一个键）",
		"# 末尾注释",
		"api-key: 'secret-key'",
		"listen-port: ':8199'",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("替换后丢失了 %q\n---结果---\n%s", want, out)
		}
	}
	// 新内容必须在
	if !strings.Contains(out, "name: new") {
		t.Errorf("新组未写入\n%s", out)
	}
	// 旧内容必须不在
	if strings.Contains(out, "name: old") {
		t.Errorf("旧组未移除\n%s", out)
	}
	// 结果必须是合法 YAML
	var probe map[string]interface{}
	if err := yaml.Unmarshal([]byte(out), &probe); err != nil {
		t.Fatalf("替换结果不是合法 YAML: %v\n%s", err, out)
	}
	// groups 必须真的被解析成新组
	groups, ok := probe["groups"].([]interface{})
	if !ok || len(groups) != 1 {
		t.Errorf("groups 解析异常，期望 1 组，实际 %v", probe["groups"])
	}
	first, _ := groups[0].(map[string]interface{})
	if first["name"] != "new" {
		t.Errorf("groups[0].name = %v, want new", first["name"])
	}
}

// TestReplaceTopLevelSectionCRLF 保留 CRLF 行尾。
// Windows 下配置文件是 CRLF，混进 LF 会让整个文件行尾不一致。
func TestReplaceTopLevelSectionCRLF(t *testing.T) {
	src := "# 注释\r\napi-key: 'k'\r\ngroups:\r\n- name: old\r\nlisten-port: ':8199'\r\n"
	out := replaceTopLevelSection(src, "groups", "groups:\n- name: new")

	if !strings.Contains(out, "\r\n") {
		t.Fatalf("CRLF 文件被改成了 LF")
	}
	if strings.Contains(out, "name: old") {
		t.Errorf("旧组未移除")
	}
	if !strings.Contains(out, "name: new") {
		t.Errorf("新组未写入")
	}
	// 不允许出现裸 LF（\n 前面不是 \r）
	for i := 0; i < len(out); i++ {
		if out[i] == '\n' && (i == 0 || out[i-1] != '\r') {
			t.Errorf("位置 %d 出现裸 LF，破坏 CRLF 一致性", i)
			break
		}
	}
}

// assertNoBareLF 断言文本里没有裸 LF（每个 \n 前必须是 \r）。
func assertNoBareLF(t *testing.T, out string) {
	t.Helper()
	for i := 0; i < len(out); i++ {
		if out[i] == '\n' && (i == 0 || out[i-1] != '\r') {
			t.Fatalf("位置 %d 出现裸 LF，破坏 CRLF 一致性\n%q", i, out)
		}
	}
}

// TestReplaceTopLevelSectionMissingKeyCRLF 固化 app-core-5：
// 目标键不存在时的追加分支也必须跟随 CRLF 行尾。
// 修复前 block 最后一行不含 \r，函数补的又是裸 "\n"，文件末尾混入 LF。
func TestReplaceTopLevelSectionMissingKeyCRLF(t *testing.T) {
	src := "api-key: 'k'\r\nlisten-port: ':8199'\r\n"
	out := replaceTopLevelSection(src, "groups", "groups:\n- name: new")

	if !strings.Contains(out, "name: new") {
		t.Fatalf("新段未追加\n%q", out)
	}
	assertNoBareLF(t, out)
}

// TestReplaceTopLevelSectionMissingKeyNoTrailingNewlineCRLF 同一分支的另一半：
// 原文没有结尾换行时，分隔符同样必须是 \r\n 而不是裸 LF。
func TestReplaceTopLevelSectionMissingKeyNoTrailingNewlineCRLF(t *testing.T) {
	src := "api-key: 'k'\r\nlisten-port: ':8199'"
	out := replaceTopLevelSection(src, "groups", "groups:\n- name: new")

	if !strings.Contains(out, "name: new") {
		t.Fatalf("新段未追加\n%q", out)
	}
	assertNoBareLF(t, out)
}

// TestMarshalGroupsBlockParses 验证生成的块本身可解析。
func TestMarshalGroupsBlockParses(t *testing.T) {
	enabled := true
	gs := []config.GroupConfig{
		{Name: "g1", URLs: []string{"https://a.example/x.yaml"}, Enabled: &enabled},
	}
	block, err := marshalGroupsBlock(gs)
	if err != nil {
		t.Fatalf("序列化失败: %v", err)
	}
	if !strings.HasPrefix(block, "groups:") {
		t.Errorf("块必须以 groups: 开头，实际:\n%s", block)
	}
	var probe struct {
		Groups []config.GroupConfig `yaml:"groups"`
	}
	if err := yaml.Unmarshal([]byte(block), &probe); err != nil {
		t.Fatalf("块无法解析: %v\n%s", err, block)
	}
	if len(probe.Groups) != 1 || probe.Groups[0].Name != "g1" {
		t.Errorf("往返后组信息不一致: %+v", probe.Groups)
	}
}
