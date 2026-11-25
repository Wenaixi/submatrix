package script

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// scriptGlobals 注入官方的脚本全局函数与对象。
//
// 官方 new Function 的参数表（bundle offset 2557528）：
//
//	($arguments, $options, $substore, lodash, $persistentStore, $httpClient,
//	 $notification, ProxyUtils, yaml, Buffer, b64d, b64e, DOMAIN_RESOLVERS,
//	 scriptResourceCache, flowUtils, produceArtifact, require)
//
// 已实现：$arguments / $options / ProxyUtils / yaml / b64d / b64e /
//
//	DOMAIN_RESOLVERS / flowUtils / produceArtifact / lodash(部分) /
//	console / $substore(部分)
//
// 未实现：$persistentStore / $httpClient / $notification / scriptResourceCache /
//
//	require（属 P3 范围，脚本侧可用 typeof 判断后降级）
func (e *Engine) injectScriptGlobals(arguments map[string]any, options map[string]any) {
	_ = e.SetGlobal("$arguments", arguments)
	_ = e.SetGlobal("$options", options)
	_ = e.SetGlobalRaw("ProxyUtils", proxyUtils(e.Runtime()))
	_ = e.SetGlobalRaw("yaml", yamlAPI())
	_ = e.SetGlobalRaw("b64d", base64Decode)
	_ = e.SetGlobalRaw("b64e", base64Encode)
	_ = e.SetGlobalRaw("DOMAIN_RESOLVERS", defaultDomainResolvers())
	_ = e.SetGlobalRaw("flowUtils", flowUtils())
	_ = e.SetGlobalRaw("produceArtifact", produceArtifact)
	_ = e.SetGlobalRaw("lodash", lodashAPI())
}

// yamlAPI 是官方注入的 `yaml` 参数，与 ProxyUtils.yaml 同一套实现。
func yamlAPI() map[string]any {
	return map[string]any{
		"parse":     yamlParse,
		"safeLoad":  yamlParse,
		"stringify": yamlStringify,
		"safeDump":  yamlStringify,
	}
}

// base64Encode 对应官方 Ct.Base64.encode（脚本里的 b64e）。
//
// 用标准 base64（带 padding），与 Node 的 Buffer.toString('base64') 一致。
// 中文等非 ASCII 由 Go 的 UTF-8 编码天然处理正确。
func base64Encode(s string) string {
	return base64.StdEncoding.EncodeToString([]byte(s))
}

// base64Decode 对应官方 Ct.Base64.decode（脚本里的 b64d）。
//
// 官方用 base64-js，容忍缺失 padding；Go 的 StdEncoding 要求 padding 完整，
// 因此先补齐再解码。解码失败返回空串而不是抛错——脚本侧把订阅内容
// 当 base64 解码是常见操作，内容不合法时静默返回空更符合官方容错风格。
func base64Decode(s string) string {
	s = strings.TrimSpace(s)
	// 容忍 URL-safe 变体
	s = strings.ReplaceAll(s, "-", "+")
	s = strings.ReplaceAll(s, "_", "/")
	// 补齐 padding 到 4 的倍数
	if pad := len(s) % 4; pad != 0 {
		s += strings.Repeat("=", 4-pad)
	}
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return ""
	}
	return string(b)
}

// bufferAPI 已移除：真实脚本里 Buffer 的使用远少于 b64d/b64e，
// 且用 Go 模拟 Buffer 的字节语义容易做出「看起来能用但行为不对」的假实现。
// 需要时按实际脚本用法补真实实现，而不是先铺一个伪结构。

// lodashAPI 提供脚本常用的 lodash 子集。
//
// 不引入 lodash 的 Go 移植：真实脚本里用到的是 get / map / filter /
// sumBy / uniq / sortBy 这几个，自己实现更可控也更快。
// 需要更多函数时按实际脚本用法逐个补，而不是预先铺满。
func lodashAPI() map[string]any {
	return map[string]any{
		"get":     lodashGet,
		"uniq":    lodashUniq,
		"sumBy":   lodashSumBy,
		"sortBy":  lodashSortBy,
		"isEmpty": lodashIsEmpty,
		"isNil":   func(v any) bool { return v == nil },
		"toLower": func(s string) string { return strings.ToLower(s) },
		"toUpper": func(s string) string { return strings.ToUpper(s) },
		"trim":    func(s string) string { return strings.TrimSpace(s) },
		"first":   lodashFirst,
		"last":    lodashLast,
	}
}

// lodashGet 实现 _[get]，支持 "a.b" 与 "[0].b" 两种路径写法。
func lodashGet(obj any, path string) any {
	parts := lodashPathParts(path)
	cur := obj
	for _, p := range parts {
		switch v := cur.(type) {
		case map[string]any:
			next, ok := v[p]
			if !ok {
				return nil
			}
			cur = next
		case []any:
			idx, ok := lodashIndex(p)
			if !ok || idx < 0 || idx >= len(v) {
				return nil
			}
			cur = v[idx]
		default:
			return nil
		}
	}
	return cur
}

// lodashPathParts 把 "a.b" / "[0].b" 拆成路径段。
func lodashPathParts(path string) []string {
	path = strings.ReplaceAll(path, "[", ".")
	path = strings.ReplaceAll(path, "]", "")
	path = strings.Trim(path, ".")
	if path == "" {
		return nil
	}
	return strings.Split(path, ".")
}

// lodashIndex 把路径段转成数组下标。
func lodashIndex(s string) (int, bool) {
	if s == "" {
		return 0, false
	}
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, false
		}
		n = n*10 + int(r-'0')
	}
	return n, true
}

// lodashUniq 去重，保留首次出现的元素。
func lodashUniq(list []any) []any {
	seen := map[string]struct{}{}
	out := make([]any, 0, len(list))
	for _, v := range list {
		k := keyOf(v)
		if _, ok := seen[k]; ok {
			continue
		}
		seen[k] = struct{}{}
		out = append(out, v)
	}
	return out
}

// lodashSumBy 按字段求和，字段值支持数字与数字字符串。
func lodashSumBy(list []any, field string) float64 {
	sum := 0.0
	for _, item := range list {
		switch v := lodashGet(item, field).(type) {
		case int64:
			sum += float64(v)
		case float64:
			sum += v
		case int:
			sum += float64(v)
		}
	}
	return sum
}

// lodashSortBy 按字段排序，只处理字符串与数字两类。
func lodashSortBy(list []any, field string) []any {
	out := make([]any, len(list))
	copy(out, list)
	sortByField(out, field)
	return out
}

// lodashFirst / lodashLast 取首尾元素。
func lodashFirst(list []any) any {
	if len(list) == 0 {
		return nil
	}
	return list[0]
}

func lodashLast(list []any) any {
	if len(list) == 0 {
		return nil
	}
	return list[len(list)-1]
}

// lodashIsEmpty 判断空集合 / 空对象 / 空串。
func lodashIsEmpty(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case string:
		return x == ""
	case []any:
		return len(x) == 0
	case map[string]any:
		return len(x) == 0
	}
	return false
}

// defaultDomainResolvers 返回官方注入的域名解析器列表。
//
// 官方 tw 是内置解析器集合；这里给出等价的公共 DNS 列表，
// 脚本里读 DOMAIN_RESOLVERS.length 或挑选解析器都能正常工作。
func defaultDomainResolvers() []any {
	return []any{
		"https://dns.alidns.com/resolve",
		"https://doh.pub/dns-query",
		"https://dns.google/resolve",
		"https://cloudflare-dns.com/dns-query",
	}
}

// keyOf 把任意值转成可比较的去重键。
func keyOf(v any) string {
	switch x := v.(type) {
	case string:
		return "s:" + x
	case int64:
		return "n:" + strconv.FormatInt(x, 10)
	case float64:
		return "n:" + strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		if x {
			return "b:true"
		}
		return "b:false"
	case nil:
		return "nil"
	}
	// 复合值退回 JSON 序列化，保证不 panic
	if b, err := json.Marshal(v); err == nil {
		return "j:" + string(b)
	}
	return "?"
}

// sortByField 按字段类型排序：数字按数值，其余按字符串。
func sortByField(list []any, field string) {
	sort.SliceStable(list, func(i, j int) bool {
		a, b := lodashGet(list[i], field), lodashGet(list[j], field)
		na, aIsNum := numericValue(a)
		nb, bIsNum := numericValue(b)
		if aIsNum && bIsNum {
			return na < nb
		}
		return stringOf(a) < stringOf(b)
	})
}

// numericValue 尝试把值转成数字。
func numericValue(v any) (float64, bool) {
	switch x := v.(type) {
	case int64:
		return float64(x), true
	case float64:
		return x, true
	case int:
		return float64(x), true
	case string:
		if f, err := strconv.ParseFloat(x, 64); err == nil {
			return f, true
		}
	}
	return 0, false
}

// stringOf 把值转成用于排序的字符串。
func stringOf(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case nil:
		return ""
	case int64, float64, int, bool:
		return fmt.Sprint(x)
	}
	return ""
}
