package save

import (
	"fmt"
	"strings"

	"github.com/goccy/go-yaml"
)

// validateRenderedTemplate 校验渲染后模板的引用完整性：
//   - 占位符残留（{{...}}）拒绝
//   - rules 里 RULE-SET 引用的名字必须在 rule-providers 中存在
//   - proxy-groups 的 use 引用必须在 proxy-providers 中存在
//   - rules 里策略组目标（末段）若不是内置动作，必须是已定义策略组或节点名
//
// 错误文案带悬空条目名，便于在预检弹窗与日志里定位是哪一条坏了。
// 只查引用不改内容；调用方决定拒绝落盘还是仅告警。
func validateRenderedTemplate(content []byte) error {
	if strings.Contains(string(content), "{{") {
		return fmt.Errorf("模板占位符残留未替换（检查 {{ProviderURL}} 拼写与 public-url）")
	}
	var m map[string]any
	if err := yaml.Unmarshal(content, &m); err != nil {
		return fmt.Errorf("渲染结果不是合法 YAML: %w", err)
	}

	ruleProviders := setOfKeys(m["rule-providers"])
	proxyProviders := setOfKeys(m["proxy-providers"])
	proxyGroups := groupNames(m["proxy-groups"])

	// proxy-groups.use 悬空检查
	if groups, ok := m["proxy-groups"].([]any); ok {
		for _, g := range groups {
			gm, ok := g.(map[string]any)
			if !ok {
				continue
			}
			if uses, ok := gm["use"].([]any); ok {
				for _, u := range uses {
					name := fmt.Sprintf("%v", u)
					if !proxyProviders[name] {
						return fmt.Errorf("策略组 %v 引用了不存在的 provider: %s", gm["name"], name)
					}
				}
			}
		}
	}

	// rules 悬空检查：RULE-SET,<name>,<target> 与末段目标
	rules, _ := m["rules"].([]any)
	for _, r := range rules {
		rs, ok := r.(string)
		if !ok {
			continue
		}
		parts := strings.Split(rs, ",")
		if len(parts) >= 2 && parts[0] == "RULE-SET" {
			if !ruleProviders[parts[1]] {
				return fmt.Errorf("规则引用了不存在的 rule-provider: %s（规则: %s）", parts[1], rs)
			}
		}
		if len(parts) >= 2 {
			target := parts[len(parts)-1]
			// 末段是策略组目标时必须存在；REJECT/DIRECT/MATCH 等动作名跳过。
			// 最后一项规则通常是 MATCH,<组名>，也要查。
			if !isBuiltinTarget(target) && !proxyGroups[target] {
				// 目标也可能是节点名（模板合并后由 proxies 提供），
				// 渲染校验阶段 proxies 可能为空列表——只在明显悬空时报错：
				// 目标不在策略组且不在内置动作集合里，又不是已合并节点名时才算悬空。
				// 这里保守：仅对 MATCH/RULE-SET 末段目标做组存在性检查。
				if parts[0] == "MATCH" || parts[0] == "RULE-SET" {
					return fmt.Errorf("规则目标策略组不存在: %s（规则: %s）", target, rs)
				}
			}
		}
	}
	return nil
}

func setOfKeys(v any) map[string]bool {
	out := map[string]bool{}
	if mp, ok := v.(map[string]any); ok {
		for k := range mp {
			out[k] = true
		}
	}
	return out
}

func groupNames(v any) map[string]bool {
	out := map[string]bool{}
	if list, ok := v.([]any); ok {
		for _, g := range list {
			if gm, ok := g.(map[string]any); ok {
				if n, ok := gm["name"].(string); ok {
					out[n] = true
				}
			}
		}
	}
	return out
}

func isBuiltinTarget(t string) bool {
	switch t {
	case "REJECT", "DIRECT", "REJECT-DROP", "PASS", "COMPATIBLE":
		return true
	}
	return strings.HasPrefix(t, "REJECT")
}
