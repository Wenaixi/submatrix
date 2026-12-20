package parse

import (
	"fmt"
	"log/slog"
	"net/url"
	"strings"

	"github.com/Wenaixi/submatrix/utils"
	"github.com/goccy/go-yaml"
	"github.com/metacubex/mihomo/common/convert"
)

// stripURLForLog 把订阅 URL 脱敏后供日志使用：只记 scheme 与 host，不记 query/userinfo。
func stripURLForLog(raw string) string {
	if raw == "" {
		return ""
	}
	if u, err := url.Parse(raw); err == nil && u.Host != "" {
		u.RawQuery = ""
		u.User = nil
		u.Fragment = ""
		return u.Scheme + "://" + u.Host + u.Path
	}
	if i := strings.IndexByte(raw, '?'); i >= 0 {
		head := raw[:i]
		if strings.Contains(head, "@") {
			return "invalid-url"
		}
		return head
	}
	if i := strings.IndexByte(raw, '#'); i >= 0 {
		head := raw[:i]
		if strings.Contains(head, "@") {
			return "invalid-url"
		}
		return head
	}
	if strings.Contains(raw, "@") {
		return "invalid-url"
	}
	return raw
}

// ParseSubscriptionDataStream 流式解析订阅数据，避免在单次调用内构造完整的
// []map[string]any
//
// yield 返回 false 时立即停止后续解析（函数返回 nil，不是 error）。
// 若所有解析器都未识别该格式，返回非 nil error，调用方应 fallback 到
// FallbackExtractV2Ray（兜底命中量通常很小，不需要流式处理）。
func ParseSubscriptionDataStream(
	data []byte,
	subURL string,
	yield func(map[string]any) bool,
) (map[string]int, error) {
	return ParseSubscriptionDataStreamWithCounter(data, subURL, yield, nil)
}

// ParseSubscriptionDataStreamWithCounter 是流式入口的计数器版本：
// 本次调用的行级失败只累加到 fc。fc 为 nil 时内部仍新建计数器（不回写全局差值口径外的值），
// 调用方要取失败数应传入自有计数器并用 Load() 读取，只认胜出路那一份。
func ParseSubscriptionDataStreamWithCounter(
	data []byte,
	subURL string,
	yield func(map[string]any) bool,
	fc *FailCounter,
) (map[string]int, error) {
	if fc == nil {
		fc = NewFailCounter()
	}
	return parseSubscriptionDataStreamC(data, subURL, yield, fc)
}

func parseSubscriptionDataStreamC(
	data []byte,
	subURL string,
	yield func(map[string]any) bool,
	fc *FailCounter,
) (map[string]int, error) {
	stats := make(map[string]int, 6)

	drain := func(nodes []map[string]any, key string) bool {
		for i, n := range nodes {
			nodes[i] = nil
			if n == nil {
				continue
			}
			if !yield(n) {
				return false
			}
			stats[key]++
		}
		return true
	}

	// ── 1. Sing-Box with metadata
	if nodes := ParseSingBoxWithMetadataWithCounter(data, fc); len(nodes) > 0 {
		slog.Debug("解析成功", "订阅", stripURLForLog(subURL), "格式", "Sing-Box(Metadata)", "节点", len(nodes))
		drain(nodes, "SingBox-Metadata")
		return stats, nil
	}

	// ── 2a. 标准 Clash/Mihomo 配置：定位 proxies 块，分块流式解析（峰值内存与订阅大小无关）。
	//    不适用或没有解析出节点时原样退回下面的整体解析，行为与改动前一致。
	var chunkFail int
	if streamClashProxies(data, func(node map[string]any) bool {
		if !yield(node) {
			return false
		}
		stats["Mihomo/Clash"]++
		return true
	}, &chunkFail) {
		slog.Debug("解析成功", "订阅", stripURLForLog(subURL), "格式", "Mihomo/Clash(分块)", "节点", stats["Mihomo/Clash"], "分块失败节点", chunkFail)
		if chunkFail > 0 {
			stats["ChunkFailed"] = chunkFail
		}
		return stats, nil
	}
	// 分块未产出任何节点时（handled=false）不保留 ChunkFailed：
	// 后续行级解析会重新尝试同一批坏条目并按条目计数，否则同源失败会被计两次。

	// ── 2a'. 整份文档是节点映射列表（- {name: …}）：同样分块解析
	chunkFail = 0
	if streamRootList(data, func(node map[string]any) bool {
		if !yield(node) {
			return false
		}
		stats["GeneralJSON"]++
		return true
	}, &chunkFail) {
		slog.Debug("解析成功", "订阅", stripURLForLog(subURL), "格式", "General YAML List(分块)", "节点", stats["GeneralJSON"], "分块失败节点", chunkFail)
		if chunkFail > 0 {
			stats["ChunkFailed"] = chunkFail
		}
		return stats, nil
	}

	// ── 2b. YAML / JSON 整体解析
	//    base64 / 逐行链接 / ip:port / 网页等内容不可能解析成 map 或 list，直接跳过，
	//    省下对整份数据构建一遍 YAML AST 的时间和内存。
	//
	// 【2026-11-26 加固】含 YAML 别名的文档不整体解析，直接放弃。
	// 此前分块解析遇到别名会「退回整体解析」，而整体解析会完整展开别名：
	// 385 字节的别名词典可展开出上百万个对象（goccy 的 maxDecodeDepth=10000
	// 只限制嵌套深度，挡不住横向指数膨胀）。这条退回路径正好把
	// 「内存可控的分块解析」换成了「内存不可控的整体解析」，方向是反的。
	// 含别名的 Clash 订阅在实践中罕见。注意这不是无损兜底：行级 YAML 入口
	// （extractAndParseProxiesC / parseYamlFlowListImpl）同样拒绝别名，跨行
	// 锚点在逐行解析里本来也无法展开，因此含别名的订阅会被整份丢弃。
	// 这是防别名炸弹的有意安全取舍；若要保留合法 anchor 订阅，必须先在
	// 展开规模可估时才放行整体解析，不能只删掉这里的检查。
	var generic any
	var yamlErr error // 整体解析失败的原因，仅在所有解析器都未命中时带出
	// 体积与结构先行短路，别名全量扫描放最后：命中前两条时根本不会做整体解析，
	// 再扫一遍别名字节纯属浪费（行级入口各自另有别名防护，见 convert.go）。
	tooLarge := len(data) > fullParseMaxBytes
	structured := looksStructured(data)
	hasAlias := !tooLarge && structured && hasYamlAlias(data)
	if tooLarge || !structured || hasAlias {
		if hasAlias {
			slog.Warn("订阅含 YAML 别名，跳过整体解析以防内存放大", "订阅", stripURLForLog(subURL))
		} else if tooLarge {
			// 与 convert.go / parse.go 同口径：超大正文交给分块与行级解析。
			slog.Warn("订阅体积超过整份解析上限，跳过整体解析", "订阅", stripURLForLog(subURL), "size", len(data))
		}
		generic = nil
	} else if err := yaml.Unmarshal(data, &generic); err != nil {
		generic = nil
		yamlErr = err
	}
	if generic != nil {
		switch val := generic.(type) {
		case map[string]any:
			if proxies, ok := val["proxies"].([]any); ok {
				slog.Debug("解析成功", "订阅", stripURLForLog(subURL), "格式", "Mihomo/Clash", "节点", len(proxies))
				for i, p := range proxies {
					proxies[i] = nil
					if node, ok := p.(map[string]any); ok {
						if !yield(node) {
							return stats, nil
						}
						stats["Mihomo/Clash"]++
					}
				}
				return stats, nil
			}
			if outbounds, ok := val["outbounds"].([]any); ok {
				nodes := ConvertSingBoxOutboundsWithCounter(outbounds, fc)
				slog.Debug("解析成功", "订阅", stripURLForLog(subURL), "格式", "Sing-Box(JSON)", "节点", len(nodes))
				drain(nodes, "SingBox-JSON")
				return stats, nil
			}
			if nodes := ConvertProtocolMapWithCounter(val, fc); len(nodes) > 0 {
				slog.Debug("解析成功", "订阅", stripURLForLog(subURL), "格式", "Non-Standard JSON", "节点", len(nodes))
				drain(nodes, "NonStandard-JSON")
				return stats, nil
			} else if hasKnownProtocolKey(val) {
				// 映射分支已消费这份 JSON：不能再落到行级解析，
				// 否则同一个坏链接会被映射与行级各计一次（实测 fc=2）。
				return stats, fmt.Errorf("未知格式")
			}
		case []any:
			if len(val) == 0 {
				return stats, nil
			}
			if _, ok := val[0].(string); ok {
				slog.Debug("解析成功", "订阅", stripURLForLog(subURL), "格式", "String List", "节点", len(val))
				strList := make([]string, 0, len(val))
				for _, v := range val {
					if s, ok := v.(string); ok {
						strList = append(strList, s)
					}
				}
				nodes, d := parseProxyLinksAndConvertC(strList, subURL, fc)
				stats["BatchDedup"] += d // ← 批次去重数汇入 stats
				drain(nodes, "StringList")
				return stats, nil
			}
			if _, ok := val[0].(map[string]any); ok {
				nodes := ConvertGeneralJSONArrayWithCounter(val, fc)
				slog.Debug("解析成功", "订阅", stripURLForLog(subURL), "格式", "General JSON List", "节点", len(nodes))
				drain(nodes, "GeneralJSON")
				return stats, nil
			}
		}
	}

	// ── 3. 行级格式：多解析器可能命中同一节点，必须跨解析器去重
	//    去重 key 与全局去重保持一致，使用 GenerateProxyKey
	lineSeen := make(map[string]struct{}, 4096)
	lineDeduped := 0

	// drainLine 在 yield 前做跨解析器去重，被去掉的节点计入 lineDeduped
	drainLine := func(nodes []map[string]any, key string) bool {
		for i, n := range nodes {
			nodes[i] = nil
			if n == nil {
				continue
			}
			k := utils.NodeKey(n)
			if _, dup := lineSeen[k]; dup {
				lineDeduped++
				continue
			}
			lineSeen[k] = struct{}{}
			if !yield(n) {
				return false
			}
			stats[key]++
		}
		return true
	}

	anyHit := false
	v2rayOK := false // 整体 ConvertsV2Ray 是否成功：成功时逐行解析可跳过已转换过的标准链接行
	v2rayFailed := false

	if nodes, err := convert.ConvertsV2Ray(data); err == nil && len(nodes) > 0 {
		anyHit = true
		v2rayOK = true
		slog.Debug("使用了convert.ConvertsV2Ray", "长度", len(nodes))
		if !drainLine(toNormalizeNodesWithCounter(nodes, fc), "V2Ray-Base64") {
			stats["LineDedup"] = lineDeduped
			return stats, nil
		}
	} else if err != nil {
		// 整份调用失败只在没有其它失败来源、且整份无任何命中时补 1 次块级计数；
		// 后续逐行解析会按坏行数精确计数，避免同一批坏行双计。
		v2rayFailed = true
	}
	if nodes, d := parseRawLinesOptC(data, subURL, v2rayOK, fc); len(nodes) > 0 {
		anyHit = true
		stats["BatchDedup"] += d // ← parseRawLines 内部批次去重数
		if !drainLine(nodes, "RawLines") {
			stats["LineDedup"] = lineDeduped
			return stats, nil
		}
	}
	if nodes := extractAndParseProxiesC(data, fc); len(nodes) > 0 {
		anyHit = true
		if !drainLine(nodes, "ProxiesBlock") {
			stats["LineDedup"] = lineDeduped
			return stats, nil
		}
	}
	if nodes := parseYamlFlowListC(data, fc); len(nodes) > 0 {
		anyHit = true
		if !drainLine(nodes, "YamlFlow") {
			stats["LineDedup"] = lineDeduped
			return stats, nil
		}
	}
	// 注：ParseSurfboardProxies 直接调用 ParseBracketKVProxies，二者解析结果完全相同，
	// 这里不再单独调用 Surfboard（它的产出会被上面的跨解析器去重全部丢弃），统一由下面的 BracketKV 处理。
	if nodes := ParseV2RayJSONLinesWithCounter(data, fc); len(nodes) > 0 {
		anyHit = true
		if !drainLine(nodes, "V2RayJSON") {
			stats["LineDedup"] = lineDeduped
			return stats, nil
		}
	}
	if nodes := ParseBracketKVProxiesWithCounter(data, fc); len(nodes) > 0 {
		anyHit = true
		if !drainLine(nodes, "BracketKV") {
			stats["LineDedup"] = lineDeduped
			return stats, nil
		}
	}

	// 把解析器内部去重数记入 stats，供调用方还原原始候选数
	stats["LineDedup"] = lineDeduped

	if anyHit {
		return stats, nil
	}
	if v2rayFailed && fc.Load() == 0 {
		addLineFail(fc, 1)
	}
	// 整体 YAML 解析失败过时把原因带出，便于区分「不是订阅」与「语法损坏」。
	if yamlErr != nil {
		return stats, fmt.Errorf("未知格式: %w", yamlErr)
	}
	return stats, fmt.Errorf("未知格式")
}
