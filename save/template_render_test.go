package save

import (
	"strings"
	"testing"

	"github.com/goccy/go-yaml"
)

// renderYAML 把片段包成完整模板 map 再序列化，喂给校验函数。
func renderYAML(t *testing.T, frag string) []byte {
	t.Helper()
	var m map[string]any
	if err := yaml.Unmarshal([]byte(frag), &m); err != nil {
		t.Fatalf("用例 YAML 不合法: %v", err)
	}
	out, err := yaml.Marshal(m)
	if err != nil {
		t.Fatalf("序列化失败: %v", err)
	}
	return out
}

// TestValidateRenderedDanglingRuleSet 悬空 RULE-SET 引用必须被拦并指名条目。
func TestValidateRenderedDanglingRuleSet(t *testing.T) {
	data := renderYAML(t, `
rule-providers:
  Ads:
    type: http
    behavior: domain
    format: yaml
    url: https://example.com/ads.yaml
proxy-groups:
  - name: G
    type: select
    proxies: [DIRECT]
rules:
  - RULE-SET,Gone,REJECT
`)
	err := validateRenderedTemplate(data)
	if err == nil || !strings.Contains(err.Error(), "Gone") {
		t.Fatalf("应拦下悬空引用 Gone，得到 err=%v", err)
	}
}

// TestValidateRenderedDanglingProvider 规则引用了不存在的策略组不应误报悬空；
// proxy-group 引用不存在的 provider 必须被拦。
func TestValidateRenderedDanglingProvider(t *testing.T) {
	data := renderYAML(t, `
proxy-providers:
  ProviderALL:
    type: http
    url: https://example.com/all.yaml
proxy-groups:
  - name: G
    type: select
    use: [ProviderALL, MissingProvider]
rules:
  - MATCH,G
`)
	err := validateRenderedTemplate(data)
	if err == nil || !strings.Contains(err.Error(), "MissingProvider") {
		t.Fatalf("应拦下悬空 provider 引用，得到 err=%v", err)
	}
}

// TestValidateRenderedOK 合法模板放行（RULE-SET 命中、组引用合法）。
func TestValidateRenderedOK(t *testing.T) {
	data := renderYAML(t, `
rule-providers:
  Ads:
    type: http
    behavior: domain
    format: yaml
    url: https://example.com/ads.yaml
proxy-providers:
  ProviderALL:
    type: http
    url: https://example.com/all.yaml
proxy-groups:
  - name: G
    type: select
    use: [ProviderALL]
rules:
  - RULE-SET,Ads,REJECT
  - MATCH,G
`)
	if err := validateRenderedTemplate(data); err != nil {
		t.Fatalf("合法模板应放行，得到: %v", err)
	}
}

// TestValidateRenderedDanglingGroupProxy 策略组 proxies 列表里的悬空名字必须被拦。
// 此前只查 use，proxies 里的坏引用要等客户端加载才报错。
func TestValidateRenderedDanglingGroupProxy(t *testing.T) {
	data := renderYAML(t, `
proxy-groups:
  - name: G
    type: select
    proxies: [DIRECT, MissingGroup]
rules:
  - MATCH,G
`)
	err := validateRenderedTemplate(data)
	if err == nil || !strings.Contains(err.Error(), "MissingGroup") {
		t.Fatalf("应拦下悬空策略组引用，得到 err=%v", err)
	}
}

// TestValidateRenderedGroupProxyTargets 合法目标（组/节点/provider/内置动作）放行。
func TestValidateRenderedGroupProxyTargets(t *testing.T) {
	data := renderYAML(t, `
proxy-providers:
  ProviderALL:
    type: http
    url: https://example.com/all.yaml
proxy-groups:
  - name: A
    type: select
    proxies: [DIRECT, REJECT, ProviderALL, B]
  - name: B
    type: select
    proxies: [A, node-1]
proxies:
  - {name: node-1, type: ss, server: 1.2.3.4, port: 8388, cipher: aes-128-gcm, password: pw}
rules:
  - MATCH,A
`)
	if err := validateRenderedTemplate(data); err != nil {
		t.Fatalf("合法目标应放行，得到: %v", err)
	}
}

// TestValidateRenderedDanglingSubRule SUB-RULE 引用的子规则名必须存在。
func TestValidateRenderedDanglingSubRule(t *testing.T) {
	data := renderYAML(t, `
proxy-groups:
  - name: G
    type: select
    proxies: [DIRECT]
sub-rules:
  Block:
    rules:
      - MATCH,DIRECT
rules:
  - SUB-RULE,Missing,G
`)
	err := validateRenderedTemplate(data)
	if err == nil || !strings.Contains(err.Error(), "Missing") {
		t.Fatalf("应拦下悬空的 SUB-RULE 子规则引用，得到 err=%v", err)
	}
}

// TestValidateRenderedSubRuleOK 合法 SUB-RULE 引用放行。
func TestValidateRenderedSubRuleOK(t *testing.T) {
	data := renderYAML(t, `
proxy-groups:
  - name: G
    type: select
    proxies: [DIRECT]
sub-rules:
  Block:
    rules:
      - MATCH,DIRECT
rules:
  - SUB-RULE,Block,G
`)
	if err := validateRenderedTemplate(data); err != nil {
		t.Fatalf("合法 SUB-RULE 应放行，得到: %v", err)
	}
}

// TestValidateRenderedPlaceholder 占位符残留 → 拒绝（与 Task 1 残留检查同语义）。
func TestValidateRenderedPlaceholder(t *testing.T) {
	data := renderYAML(t, `
proxy-providers:
  ProviderALL:
    type: http
    url: "{{ProviderURL}}"
rules:
  - MATCH,DIRECT
`)
	if err := validateRenderedTemplate(data); err == nil {
		t.Fatal("占位符残留应被拒绝")
	}
}
