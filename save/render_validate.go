package save

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/goccy/go-yaml"
)

// ruleTailModifiers 是规则末段修饰符集合（r8saveconv-2/3）。
// 取目标前先从末尾逐段剥离这些修饰符，再校验其前一段。
// 统一处理整个集合，不再只特判某一个字面量。
var ruleTailModifiers = map[string]bool{
	"no-resolve": true,
	"src":        true,
}

// placeholderRe 匹配模板占位符残留（r8saveconv-7）。
var placeholderRe = regexp.MustCompile(`\{\{[^}]*\}\}`)

// ruleTargetOf 从规则串里取出策略组目标：先剥离尾随修饰符段，
// 再取最后一段。修饰符集合统一处理（no-resolve/src 等），
// 不只特判单个字面量；剥完为空则返回空串，由调用方决定是否报错。
func ruleTargetOf(parts []string) string {
	seg := parts
	for len(seg) > 0 && ruleTailModifiers[strings.TrimSpace(seg[len(seg)-1])] {
		seg = seg[:len(seg)-1]
	}
	if len(seg) == 0 {
		return ""
	}
	return strings.TrimSpace(seg[len(seg)-1])
}

// validateRenderedTemplate 校验渲染后模板的引用完整性：
//   - 占位符残留由 scanTemplatePlaceholders 在落盘前结构化全字段扫（本函数查 provider url 字段，节点名含 {{x}} 不误拒）
//   - rules 里 RULE-SET 引用的名字必须在 rule-providers 中存在
//   - proxy-groups 的 use 引用必须在 proxy-providers 中存在
//   - proxy-groups 的 proxies 列表名字必须是已定义策略组、节点、provider 或内置动作
//   - rules 里 SUB-RULE 的子规则名必须在 sub-rules 顶层键中存在
//   - rules 里策略组目标若不是内置动作，必须是已定义策略组、节点名或 sub-rules 键
//   - proxy-providers / rule-providers 缺 type 也校验 url（file/inline 无 url 语义除外；其 url 若存在含 {{}} 仍由 S3 拦）
//
// 错误文案带悬空条目名，便于在预检弹窗与日志里定位是哪一条坏了。
// 只查引用不改内容；调用方决定拒绝落盘还是仅告警。
func validateRenderedTemplate(content []byte) error {
	var m map[string]any
	if err := yaml.Unmarshal(content, &m); err != nil {
		return fmt.Errorf("渲染结果不是合法 YAML: %w", err)
	}
	return validateRenderedTemplateMap(m)
}

// validateRenderedTemplateMap 是 validateRenderedTemplate 的「已解析」形态：
// 与占位符扫描共用同一次 Unmarshal 结果，避免同一份模板被重复解析。
func validateRenderedTemplateMap(m map[string]any) error {
	ruleProviders := setOfKeys(m["rule-providers"])
	proxyProviders := setOfKeys(m["proxy-providers"])
	proxyGroups := groupNames(m["proxy-groups"])
	// r8saveconv-5：proxies 列表提取 name 字段建集合（仿 groupNames），
	// 节点名为目标的合法规则（如 MATCH,节点名）放行，不再误判策略组不存在。
	proxyNames := groupNames(m["proxies"])
	// r8saveconv-6：sub-rules 顶层键并入目标允许集（SUB-RULE 模板回归）。
	subRules := setOfKeys(m["sub-rules"])

	for _, section := range []string{"proxy-providers", "rule-providers"} {
		providers, _ := m[section].(map[string]any)
		for name, pv := range providers {
			pm, ok := pv.(map[string]any)
			if !ok {
				continue
			}
			typ, _ := pm["type"].(string)
			typ = strings.TrimSpace(typ)
			// S2：file/inline 无 url 语义时放行 url 必填校验（合法 inline 空 url 过）；
			// 但有 url 时仍校验其合法性（inline url={{x}} 由 scanTemplatePlaceholders 拒，
			// 此处 url 非 http/https 绝对地址亦拒）。无 url 放行保持。
			if strings.EqualFold(typ, "file") || strings.EqualFold(typ, "inline") {
				rawVal, hasURL := pm["url"]
				if !hasURL || rawVal == nil {
					continue
				}
				rawURL, isStr := rawVal.(string)
				if !isStr {
					return fmt.Errorf("provider %s 条目 %s 的 url 非法（须为字符串）: %v", section, name, rawVal)
				}
				rawURL = strings.TrimSpace(rawURL)
				if rawURL == "" {
					continue
				}
				if placeholderRe.MatchString(rawURL) {
					return fmt.Errorf("模板占位符残留未替换（provider %s 条目 %s url 仍含占位符）: %q", section, name, rawURL)
				}
				u, perr := url.Parse(rawURL)
				if perr != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
					return fmt.Errorf("provider %s 条目 %s 的 url 非法（须为绝对 http/https 地址）: %q", section, name, rawURL)
				}
				continue
			}
			rawURL, _ := pm["url"].(string)
			rawURL = strings.TrimSpace(rawURL)
			if placeholderRe.MatchString(rawURL) {
				return fmt.Errorf("模板占位符残留未替换（provider %s 条目 %s url 仍含占位符）: %q", section, name, rawURL)
			}
			u, perr := url.Parse(rawURL)
			if rawURL == "" || perr != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
				return fmt.Errorf("provider %s 条目 %s 的 url 非法（须为绝对 http/https 地址）: %q", section, name, rawURL)
			}
		}
	}

	// proxy-groups.use 悬空检查 + proxies 列表悬空检查。
	// 列表统一走 mapList / listValues：YAML 反序列化得到 []any，
	// 生产路径直接写入的 Go 切片是 []map[string]any / []string，
	// 只认 []any 会让整段校验在另一种形态下静默跳过。
	for _, gm := range mapList(m["proxy-groups"]) {
		for _, u := range listValues(gm["use"]) {
			name := fmt.Sprintf("%v", u)
			if !proxyProviders[name] {
				return fmt.Errorf("策略组 %v 引用了不存在的 provider: %s", gm["name"], name)
			}
		}
		// proxies 列表同样可能悬空：目标允许集 = 策略组 ∪ 节点名 ∪ provider 名
		// ∪ 内置动作。GLOBAL 不在此列：它在组解析完之后才创建，
		// 写进成员列表会被 mihomo 拒绝（见 isBuiltinRuleTarget 注释）。
		for _, pv := range listValues(gm["proxies"]) {
			name := fmt.Sprintf("%v", pv)
			if !proxyGroups[name] && !proxyNames[name] && !proxyProviders[name] &&
				!isBuiltinTarget(name) {
				return fmt.Errorf("策略组 %v 引用了不存在的节点/策略组/provider: %s", gm["name"], name)
			}
		}
	}

	// rules 顶层检查 + sub-rules 内部递归
	if err := validateRulesList(m["rules"], ruleProviders, proxyGroups, proxyNames, subRules, "rules"); err != nil {
		return err
	}
	if subs, ok := m["sub-rules"].(map[string]any); ok {
		for key, sv := range subs {
			sm, ok := sv.(map[string]any)
			if !ok {
				return fmt.Errorf("sub-rules 条目非对象（sub-rules.%s）: %v", key, sv)
			}
			if err := validateRulesList(sm["rules"], ruleProviders, proxyGroups, proxyNames, subRules, "sub-rules."+key); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateRulesList(raw any, ruleProviders, proxyGroups, proxyNames, subRules map[string]bool, where string) error {
	rules, _ := raw.([]any)
	for _, r := range rules {
		rs, ok := r.(string)
		if !ok {
			return fmt.Errorf("规则非字符串（%s）: %v", where, r)
		}
		parts := strings.Split(rs, ",")
		for i := range parts {
			parts[i] = strings.TrimSpace(parts[i])
		}
		if len(parts) >= 2 && parts[0] == "RULE-SET" {
			ref := strings.TrimSpace(parts[1])
			if !ruleProviders[ref] {
				return fmt.Errorf("规则引用了不存在的 rule-provider: %s（规则: %s）", ref, rs)
			}
		}
		// SUB-RULE 的第二段是子规则名，必须在 sub-rules 顶层键里存在。
		if len(parts) >= 2 && parts[0] == "SUB-RULE" {
			ref := parts[1]
			if !subRules[ref] {
				return fmt.Errorf("规则引用了不存在的 sub-rule: %s（规则: %s）", ref, rs)
			}
		}
		if len(parts) >= 2 {
			target := ruleTargetOf(parts)
			if target == "" {
				continue
			}
			if !isBuiltinRuleTarget(target) && !proxyGroups[target] && !proxyNames[target] && !subRules[target] {
				return fmt.Errorf("规则目标策略组不存在: %s（规则: %s）", target, rs)
			}
		}
	}
	return nil
}

func setOfKeys(v any) map[string]bool {
	out := map[string]bool{}
	if mp, ok := v.(map[string]any); ok {
		for k := range mp {
			out[strings.TrimSpace(k)] = true
		}
	}
	return out
}

// groupNames 收集列表项的 name 字段。
// 必须同时接受 []any 与 []map[string]any：前者来自 YAML 反序列化，
// 后者来自生产路径直接写入的 Go 切片（buildGroupMihomoYAML 的 merged["proxies"]）。
// 只认 []any 会让生产路径的节点名集合恒为空，规则目标与策略组成员
// 写节点名时被误判不存在，整份模板校验失败并降级为裸节点列表。
func groupNames(v any) map[string]bool {
	out := map[string]bool{}
	for _, gm := range mapList(v) {
		if n, ok := gm["name"].(string); ok {
			out[strings.TrimSpace(n)] = true
		}
	}
	return out
}

// mapList 归一化「对象列表」的两种形态：YAML 反序列化得到 []any，
// 生产路径直接写入的 Go 切片是 []map[string]any（见 groupNames 注释）。
// 只认一种形态会让另一形态被整段静默跳过，悬空引用检查随之失效。
func mapList(v any) []map[string]any {
	switch list := v.(type) {
	case []any:
		out := make([]map[string]any, 0, len(list))
		for _, it := range list {
			if m, ok := it.(map[string]any); ok {
				out = append(out, m)
			}
		}
		return out
	case []map[string]any:
		return list
	}
	return nil
}

// listValues 归一化「标量列表」的两种形态：YAML 反序列化得到 []any，
// Go 侧直接构造的通常是 []string。统一成 []any 供后续格式化。
func listValues(v any) []any {
	switch list := v.(type) {
	case []any:
		return list
	case []string:
		out := make([]any, len(list))
		for i, s := range list {
			out[i] = s
		}
		return out
	}
	return nil
}

func isBuiltinTarget(t string) bool {
	switch t {
	case "REJECT", "DIRECT", "REJECT-DROP", "PASS", "COMPATIBLE":
		return true
	}
	return false
}

// isBuiltinRuleTarget 判断规则目标是否可用：内置动作之外还有 GLOBAL。
//
// GLOBAL 是 mihomo 隐式总组，但它在所有 proxy-groups 解析完之后才创建：
// 规则在组就绪后解析，所以 MATCH,GLOBAL 合法；策略组的 proxies 成员在
// ParseProxyGroup 阶段解析，此时 GLOBAL 尚不存在（mihomo v1.19.34 实测报
// 'GLOBAL' not found），因此成员侧不特判放行。
// 用户自建同名组仍会经 proxyGroups 集合命中，不受影响。
func isBuiltinRuleTarget(t string) bool {
	return isBuiltinTarget(t) || t == "GLOBAL"
}
