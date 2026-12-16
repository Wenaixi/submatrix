package processor

import (
	"regexp"
	"strings"

	"github.com/Wenaixi/submatrix/converter/model"
)

// ============ 筛选类算子 ============

// regexFilter 保留名称匹配正则的节点。
func regexFilter(ps []model.Proxy, args map[string]any) ([]model.Proxy, error) {
	pattern := argString(args, "regex", "pattern")
	if pattern == "" {
		// 参数缺失/空串按「不过滤」原样返回。
		// 不能交给 regexp.Compile("")：Go 的空正则匹配任意字符串，
		// 会让「写了算子但漏填参数」静默变成「全部保留」，
		// 与 regexDiscard 的空参数行为（全部丢弃）正好相反，用户无从察觉。
		return ps, nil
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil, err
	}
	out := make([]model.Proxy, 0, len(ps))
	for _, p := range ps {
		if re.MatchString(p.Name()) {
			out = append(out, p)
		}
	}
	return out, nil
}

// regexDiscard 丢弃名称匹配正则的节点。
func regexDiscard(ps []model.Proxy, args map[string]any) ([]model.Proxy, error) {
	pattern := argString(args, "regex", "pattern")
	if pattern == "" {
		// 同上：空正则匹配一切，取反后会把全部节点丢弃，而且返回 err == nil，
		// 调用方无法区分「用户就是想全丢」与「参数漏填」。按「不过滤」返回。
		return ps, nil
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil, err
	}
	out := make([]model.Proxy, 0, len(ps))
	for _, p := range ps {
		if !re.MatchString(p.Name()) {
			out = append(out, p)
		}
	}
	return out, nil
}

// typeFilter 按协议类型筛选。keepTypes 为保留列表，excludeTypes 为排除列表。
func typeFilter(ps []model.Proxy, args map[string]any) ([]model.Proxy, error) {
	keep := argStrings(args, "keepTypes", "types", "keep")
	exclude := argStrings(args, "excludeTypes", "exclude")
	out := make([]model.Proxy, 0, len(ps))
	for _, p := range ps {
		t := strings.ToLower(p.Type())
		if len(keep) > 0 && !containsFold(keep, t) {
			continue
		}
		if len(exclude) > 0 && containsFold(exclude, t) {
			continue
		}
		out = append(out, p)
	}
	return out, nil
}

// uselessFilter 过滤明显不可用的节点：缺地址、缺端口或协议未知。
func uselessFilter(ps []model.Proxy, _ map[string]any) ([]model.Proxy, error) {
	out := make([]model.Proxy, 0, len(ps))
	for _, p := range ps {
		if p.Server() == "" || p.Port() == 0 || p.Type() == "" {
			continue
		}
		// direct / reject 之类的内置出站不算节点
		if p.Type() == "direct" || p.Type() == "reject" {
			continue
		}
		out = append(out, p)
	}
	return out, nil
}

// regionFilter 按地区筛选。region 可以是 ISO 代码或名称关键词，
// 支持中英文与旗帜别名互认（如 HK 能同时匹配「香港」「Hong Kong」「🇭🇰」）。
func regionFilter(ps []model.Proxy, args map[string]any) ([]model.Proxy, error) {
	regions := argStrings(args, "regions", "region", "keywords")
	if len(regions) == 0 {
		return ps, nil
	}
	expanded := expandRegionAliases(regions)
	out := make([]model.Proxy, 0, len(ps))
	for _, p := range ps {
		if matchAnyRegion(p.Name(), expanded) {
			out = append(out, p)
		}
	}
	return out, nil
}

// conditionalFilter 条件筛选：按 left/op/right 表达式保留节点。
// 只实现单层条件与 and/or 组合，够覆盖真实订阅的绝大多数用法。
func conditionalFilter(ps []model.Proxy, args map[string]any) ([]model.Proxy, error) {
	out := make([]model.Proxy, 0, len(ps))
	for _, p := range ps {
		if evalCondition(p, args) {
			out = append(out, p)
		}
	}
	return out, nil
}

func matchAnyRegion(name string, regions []string) bool {
	for _, r := range regions {
		if r == "" {
			continue
		}
		if strings.Contains(strings.ToUpper(name), strings.ToUpper(r)) {
			return true
		}
	}
	return false
}

// regionAliases 是常见地区的中英文与 ISO 代码对照，用于地区筛选。
var regionAliases = map[string][]string{
	"HK": {"HK", "香港", "Hong Kong", "🇭🇰"},
	"TW": {"TW", "台湾", "Taiwan", "🇹🇼"},
	"JP": {"JP", "日本", "Japan", "🇯🇵"},
	"US": {"US", "美国", "United States", "🇺🇸"},
	"SG": {"SG", "新加坡", "Singapore", "🇸🇬"},
	"KR": {"KR", "韩国", "Korea", "🇰🇷"},
	"UK": {"UK", "GB", "英国", "United Kingdom", "🇬🇧"},
	"DE": {"DE", "德国", "Germany", "🇩🇪"},
}

func expandRegionAliases(regions []string) []string {
	expanded := make([]string, 0, len(regions)*3)
	for _, r := range regions {
		expanded = append(expanded, r)
		if alias, ok := regionAliases[strings.ToUpper(r)]; ok {
			expanded = append(expanded, alias...)
		}
	}
	return expanded
}

// ============ 操作类算子 ============

// regexRename 按正则重命名节点。
func regexRename(ps []model.Proxy, args map[string]any) ([]model.Proxy, error) {
	pattern := argString(args, "pattern", "regex")
	if pattern == "" {
		// 与 regexFilter/regexDiscard 同口径：空正则合法但会逐字插入，
		// 参数漏填时原样返回，避免整批名字被污染且无错误可查。
		return ps, nil
	}
	replacement := argString(args, "replacement", "replace")
	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil, err
	}
	out := make([]model.Proxy, 0, len(ps))
	for _, p := range ps {
		c := p.Clone()
		c.Set("name", re.ReplaceAllString(c.Name(), replacement))
		out = append(out, c)
	}
	return out, nil
}

// regexDelete 按正则删除节点名里的匹配内容。
func regexDelete(ps []model.Proxy, args map[string]any) ([]model.Proxy, error) {
	pattern := argString(args, "pattern", "regex")
	if pattern == "" {
		// 同 regexRename：当前空替换虽为空操作，守卫与兄弟函数对齐，
		// 防以后接入 replacement 参数时复制出同样的洞。
		return ps, nil
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil, err
	}
	out := make([]model.Proxy, 0, len(ps))
	for _, p := range ps {
		c := p.Clone()
		c.Set("name", re.ReplaceAllString(c.Name(), ""))
		out = append(out, c)
	}
	return out, nil
}

func splitComma(s string) []string {
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func containsFold(list []string, s string) bool {
	for _, item := range list {
		if strings.EqualFold(item, s) {
			return true
		}
	}
	return false
}
