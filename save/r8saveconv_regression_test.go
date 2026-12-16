package save

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/assets"
	"github.com/Wenaixi/submatrix/config"
	"github.com/goccy/go-yaml"
)

// TestValidateTailModifiers 锁定 r8saveconv-2/3：取目标前先剥离尾随修饰符
// （no-resolve/src 统一处理），再校验其前一段。
func TestValidateTailModifiers(t *testing.T) {
	cases := []struct{ name, frag string }{
		{"no-resolve 剥离后校验组名", `
proxy-groups:
  - name: G
    type: select
    proxies: [DIRECT]
rules:
  - IP-CIDR,127.0.0.0/8,G,no-resolve
  - MATCH,G
`},
		{"src 形态通过", `
proxy-groups:
  - name: G
    type: select
    proxies: [DIRECT]
rules:
  - SRC-IP-CIDR,192.168.0.0/16,G,src
  - MATCH,G
`},
		{"no-resolve 加悬空目标仍拦", `
proxy-groups:
  - name: G
    type: select
    proxies: [DIRECT]
rules:
  - GEOIP,CN,GoneTarget,no-resolve
  - MATCH,G
`},
	}
	for _, tc := range cases[:2] {
		data := renderYAML(t, tc.frag)
		if err := validateRenderedTemplate(data); err != nil {
			t.Errorf("[%s] 应放行，得到: %v", tc.name, err)
		}
	}
	// 第三个用例：修饰符剥离后目标悬空仍须拦下并指名
	data := renderYAML(t, cases[2].frag)
	err := validateRenderedTemplate(data)
	if err == nil || !strings.Contains(err.Error(), "GoneTarget") {
		t.Fatalf("[no-resolve 加悬空目标仍拦] 应拦下 GoneTarget，得到 err=%v", err)
	}
}

// TestValidateBuiltinPacksReplay 锁定 r8saveconv-2/3：
// Sukka/Minimal 两内置包回放通过（走完整骨架合并 + 占位符替换 + 校验链）。
func TestValidateBuiltinPacksReplay(t *testing.T) {
	for _, preset := range []string{"sukka", "minimal"} {
		pack, ok := assets.EmbeddedRulePack(preset)
		if !ok {
			t.Fatalf("预设 %s 无内置规则包", preset)
		}
		merged, err := buildSkeletonTemplate(pack)
		if err != nil {
			t.Fatalf("[%s] 骨架合并失败: %v", preset, err)
		}
		// 骨架模板不含 {{ProviderURL}}（无 proxy-providers），但仍走替换链保持一致
		content := strings.ReplaceAll(string(merged), "{{ProviderURL}}", "https://example.com/group/g/all.yaml")
		if err := validateRenderedTemplate([]byte(content)); err != nil {
			t.Errorf("[%s] 内置包回放应通过，得到: %v", preset, err)
		}
	}
}

// TestValidateNodeNameTarget 锁定 r8saveconv-5：
// proxies 列表提取 name 建集合，节点名为目标的合法规则放行。
func TestValidateNodeNameTarget(t *testing.T) {
	data := renderYAML(t, `
proxies:
  - name: node-alpha
    type: ss
    server: 1.2.3.4
    port: 8388
    cipher: aes-256-gcm
    password: p
rules:
  - MATCH,node-alpha
`)
	if err := validateRenderedTemplate(data); err != nil {
		t.Fatalf("MATCH,节点名 应放行，得到: %v", err)
	}
	// 反向：目标既非组名也非节点名仍须拦下
	bad := renderYAML(t, `
proxies:
  - name: node-alpha
    type: ss
    server: 1.2.3.4
    port: 8388
    cipher: aes-256-gcm
    password: p
rules:
  - MATCH,node-beta
`)
	if err := validateRenderedTemplate(bad); err == nil || !strings.Contains(err.Error(), "node-beta") {
		t.Fatalf("悬空目标应被拦下指名 node-beta，得到 err=%v", err)
	}
}

// TestValidateSubRulesTarget 锁定 r8saveconv-6：
// sub-rules 顶层键并入目标允许集，含 SUB-RULE 模板回归。
func TestValidateSubRulesTarget(t *testing.T) {
	data := renderYAML(t, `
sub-rules:
  BlockPCDN:
    rules:
      - DOMAIN-SUFFIX,example.com,REJECT
proxy-groups:
  - name: G
    type: select
    proxies: [DIRECT]
rules:
  - SUB-RULE,BlockPCDN,G
  - MATCH,G
`)
	if err := validateRenderedTemplate(data); err != nil {
		t.Fatalf("SUB-RULE 模板应放行，得到: %v", err)
	}
	// sub-rules 键本身作目标时也应放行（并入允许集）
	data2 := renderYAML(t, `
sub-rules:
  BlockPCDN:
    rules:
      - DOMAIN-SUFFIX,example.com,REJECT
rules:
  - MATCH,BlockPCDN
`)
	if err := validateRenderedTemplate(data2); err != nil {
		t.Fatalf("目标为 sub-rules 键应放行，得到: %v", err)
	}
}

// TestValidatePlaceholderOnlyProviderURL 锁定 r8saveconv-7：
// 占位符检查改解析后按正则 {{...}} 查字符串值（仅查 provider url 字段），
// 节点名含 {{x}} 不误拒。
func TestValidatePlaceholderOnlyProviderURL(t *testing.T) {
	// 节点名含 {{x}} 不应误拒
	data := renderYAML(t, `
proxies:
  - name: "node-{{x}}-alpha"
    type: ss
    server: 1.2.3.4
    port: 8388
    cipher: aes-256-gcm
    password: p
rules:
  - MATCH,DIRECT
`)
	if err := validateRenderedTemplate(data); err != nil {
		t.Fatalf("节点名含 {{x}} 不应误拒，得到: %v", err)
	}
	// provider url 含占位符仍须拒绝
	bad := renderYAML(t, `
proxy-providers:
  ProviderALL:
    type: http
    url: "{{ProviderURL}}"
rules:
  - MATCH,DIRECT
`)
	if err := validateRenderedTemplate(bad); err == nil {
		t.Fatal("provider url 占位符残留应被拒绝")
	}
}

// Test MRS 占位（预留三预设回放，见 TestValidateBuiltinPacksReplay 扩展）
// 实际 MRS 回放放在下方独立测试，避免与 Sukka/Minimal 混排误判。
func TestValidateMRSPackReplay(t *testing.T) {
	pack, ok := assets.EmbeddedRulePack("mrs")
	if !ok {
		t.Fatalf("mrs 预设无内置规则包")
	}
	merged, err := buildSkeletonTemplate(pack)
	if err != nil {
		t.Fatalf("骨架合并失败: %v", err)
	}
	content := strings.ReplaceAll(string(merged), "{{ProviderURL}}", "https://example.com/group/g/all.yaml")
	if err := validateRenderedTemplate([]byte(content)); err != nil {
		t.Fatalf("MRS 内置包回放应通过，得到: %v", err)
	}
}

// TestEmptyProviderURLOnlyWhenPlaceholder 锁定 r8saveconv-4：
// 空直链检查仅当模板含 {{ProviderURL}} 时执行 fail-fast。
// 模板不含占位符时，坏 public-url 不应拦下渲染。
func TestEmptyProviderURLOnlyWhenPlaceholder(t *testing.T) {
	oldCfg := config.GlobalConfig
	defer func() { config.GlobalConfig = oldCfg }()
	// public-url 含空格不合规 → groupProviderURL 返回空串
	config.GlobalConfig = &config.Config{PublicURL: "https://bad host.example.com", OutputDir: t.TempDir()}

	grp := config.ResolvedGroupConfig{Name: "g1", RulePreset: config.RulePresetDirectPure}
	proxies := []map[string]any{{
		"name": "n1", "type": "ss", "server": "1.2.3.4", "port": 8388,
		"cipher": "aes-256-gcm", "password": "p",
	}}
	// direct_pure 模板为空（走纯节点列表），不应被空直链拦下
	out, err := buildGroupMihomoYAML(grp, proxies)
	if err != nil {
		t.Fatalf("不含占位符模板不应被空直链拦下，得到: %v", err)
	}
	var m map[string]any
	if err := yaml.Unmarshal(out, &m); err != nil {
		t.Fatalf("渲染结果应为合法 YAML: %v", err)
	}
	// 校验产物确实是纯节点列表形态（无模板占位符）
	if _, ok := m["proxies"]; !ok {
		t.Fatalf("应为纯节点列表，得到 keys=%v", keysOf(m))
	}
	_ = os.Stdout
	_ = filepath.Join
}

func keysOf(m map[string]any) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	return ks
}
