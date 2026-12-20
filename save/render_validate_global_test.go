package save

import "testing"

// TestValidateRenderedTemplateGlobalOnlyAsRuleTarget 固化 GLOBAL 的不对称判据。
//
// GLOBAL 是 mihomo 隐式总组，但它在所有 proxy-groups 解析完之后才创建：
//   - 规则在组就绪后解析，因此 MATCH,GLOBAL 合法；
//   - 策略组的 proxies 成员在 ParseProxyGroup 阶段解析，此时 GLOBAL 尚不存在，
//     mihomo v1.19.34 实测报 'GLOBAL' not found，因此成员侧不得特判放行。
//
// 用户自建同名组仍会经 proxyGroups 命中，不受影响。
func TestValidateRenderedTemplateGlobalOnlyAsRuleTarget(t *testing.T) {
	cases := []struct {
		name    string
		content string
		wantErr bool
	}{
		{
			name: "规则目标放行",
			content: `
rules:
  - MATCH,GLOBAL
`,
		},
		{
			name: "策略组成员拒绝（GLOBAL 在组解析完才创建）",
			content: `
proxy-groups:
  - name: 手动选择
    type: select
    proxies:
      - GLOBAL
rules:
  - MATCH,DIRECT
`,
			wantErr: true,
		},
		{
			name: "自建同名组仍是合法成员",
			content: `
proxy-groups:
  - name: GLOBAL
    type: select
    proxies:
      - DIRECT
  - name: 手动选择
    type: select
    proxies:
      - GLOBAL
rules:
  - MATCH,手动选择
`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateRenderedTemplate([]byte(tc.content))
			if tc.wantErr && err == nil {
				t.Fatal("应为非法模板，实际通过")
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("应为合法模板，实际报错: %v", err)
			}
		})
	}
}
