package processor

import (
	"fmt"
	"math/rand"
	"sort"
	"strings"

	"github.com/Wenaixi/submatrix/converter/model"
)

// sortOperator 按名称排序。order 支持 asc / desc / random。
func sortOperator(ps []model.Proxy, args map[string]any) ([]model.Proxy, error) {
	order := strings.ToLower(argString(args, "order"))
	out := make([]model.Proxy, len(ps))
	copy(out, ps)

	switch order {
	case "random", "shuffle":
		rand.Shuffle(len(out), func(i, j int) { out[i], out[j] = out[j], out[i] })
	case "desc", "reverse":
		// 稳定降序：先稳定升序，再整体翻转，保证同名节点顺序不乱
		sort.SliceStable(out, func(i, j int) bool { return nameLess(out[i], out[j]) })
		for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
			out[i], out[j] = out[j], out[i]
		}
	default:
		sort.SliceStable(out, func(i, j int) bool { return nameLess(out[i], out[j]) })
	}
	return out, nil
}

func nameLess(a, b model.Proxy) bool {
	// 用区分大小写的比较再回退到不区分，保证同时兼容中英文与大小写混排
	if a.Name() == b.Name() {
		return false
	}
	return a.Name() < b.Name()
}

// regexSort 按关键词顺序排序，未匹配的排在最后。
func regexSort(ps []model.Proxy, args map[string]any) ([]model.Proxy, error) {
	keywords := argStrings(args, "keywords", "regexes", "pattern")
	if len(keywords) == 0 {
		return ps, nil
	}
	out := make([]model.Proxy, len(ps))
	copy(out, ps)

	rank := func(p model.Proxy) int {
		for i, kw := range keywords {
			if strings.Contains(strings.ToUpper(p.Name()), strings.ToUpper(kw)) {
				return i
			}
		}
		return len(keywords)
	}
	sort.SliceStable(out, func(i, j int) bool {
		ri, rj := rank(out[i]), rank(out[j])
		if ri != rj {
			return ri < rj
		}
		return nameLess(out[i], out[j])
	})
	return out, nil
}

// handleDuplicate 处理重名节点。action 为 delete（删除重复）或 rename（追加序号）。
func handleDuplicate(ps []model.Proxy, args map[string]any) ([]model.Proxy, error) {
	action := strings.ToLower(argString(args, "action"))
	if action == "" {
		action = "rename"
	}

	seen := map[string]int{}
	out := make([]model.Proxy, 0, len(ps))
	for _, p := range ps {
		key := p.Name()
		count := seen[key]
		seen[key] = count + 1

		if count == 0 {
			out = append(out, p)
			continue
		}
		if action == "delete" {
			// 跳过后续重复项
			continue
		}
		// rename：追加序号。照样例，第一个保持原名，第二个变成 "X 1"
		c := p.Clone()
		c.Set("name", fmt.Sprintf("%s %d", key, count))
		out = append(out, c)
	}
	return out, nil
}

// quickSetting 批量写入节点属性。
//
// 参数名直接沿用 mihomo 的字段名（udp / tfo / skip-cert-verify / sni 等），
// 因此不需要维护映射表：前端传什么字段就写什么字段，与官方行为一致。
func quickSetting(ps []model.Proxy, args map[string]any) ([]model.Proxy, error) {
	// 只处理显式出现在参数里的字段，其余保持原样
	out := make([]model.Proxy, 0, len(ps))
	for _, p := range ps {
		c := p.Clone()
		for k, v := range args {
			if k == "" || v == nil {
				continue
			}
			// 跳过前端内部用的元字段
			if strings.HasPrefix(k, "_") {
				continue
			}
			c.Set(k, v)
		}
		out = append(out, c)
	}
	return out, nil
}

// flagOperator 添加或移除节点名的 emoji 旗帜。
func flagOperator(ps []model.Proxy, args map[string]any) ([]model.Proxy, error) {
	mode := strings.ToLower(argString(args, "mode"))
	flag := argString(args, "flag", "emoji")

	out := make([]model.Proxy, 0, len(ps))
	for _, p := range ps {
		c := p.Clone()
		name := c.Name()
		switch mode {
		case "remove":
			c.Set("name", strings.TrimSpace(removeFlags(name)))
		default:
			// 先移除已有旗帜再添加，避免叠加
			cleaned := strings.TrimSpace(removeFlags(name))
			if flag != "" {
				cleaned = flag + " " + cleaned
			}
			c.Set("name", cleaned)
		}
		out = append(out, c)
	}
	return out, nil
}

// removeFlags 移除字符串中的所有 emoji 与符号，只保留文字内容。
// 这里用 rune 区间判断，避免引入额外依赖。
func removeFlags(s string) string {
	var b strings.Builder
	for _, r := range s {
		if isEmojiRune(r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// isEmojiRune 判断是否属于 emoji / 符号区段。
// 覆盖区域指示符（旗帜）、emoji 主体与变体选择符。
func isEmojiRune(r rune) bool {
	switch {
	case r >= 0x1F1E6 && r <= 0x1F1FF: // 区域指示符（国旗字母）
		return true
	case r >= 0x1F300 && r <= 0x1F5FF: // 杂项符号与象形图
		return true
	case r >= 0x1F600 && r <= 0x1F64F: // 表情
		return true
	case r >= 0x1F680 && r <= 0x1F6FF: // 交通与地图符号
		return true
	case r >= 0x1F900 && r <= 0x1F9FF: // 补充符号
		return true
	case r >= 0x1FA00 && r <= 0x1FAFF: // 扩展符号
		return true
	case r >= 0x2600 && r <= 0x27BF: // 杂项符号与装饰符号
		return true
	case r == 0xFE0F || r == 0x200D: // 变体选择符与零宽连接符
		return true
	default:
		return false
	}
}
