package parse

import (
	"bufio"
	"bytes"
	"fmt"
	"log/slog"
	"strings"

	"github.com/Wenaixi/submatrix/utils"
	"github.com/goccy/go-yaml"
	"github.com/metacubex/mihomo/common/convert"
)

// 协议映射表：Key 为常见的缩写或别名，Value 为标准协议头
var protocolSchemes = map[string]string{
	// Hysteria
	"hysteria2": "hysteria2://", "hy2": "hysteria2://",
	"hysteria": "hysteria://", "hy": "hysteria://",
	// Standard
	"http": "http://", "https": "https://",
	"socks5": "socks5://", "socks5h": "socks5h://", "socks4": "socks4://", "socks": "socks://",
	// V2Ray / Others
	"vmess": "vmess://", "vless": "vless://",
	"trojan":      "trojan://",
	"shadowsocks": "ss://", "ss": "ss://", "ssr": "ssr://",
	"tuic": "tuic://", "tuic5": "tuic://",
	"juicity":   "juicity://",
	"wireguard": "wireguard://", "wg": "wg://",
	"mieru":       "mierus://",
	"anytls":      "anytls://",
	"openvpn":     "openvpn://",
	"snell":       "snell://",
	"ssh":         "ssh://",
	"sudoku":      "sudoku://",
	"masque":      "masque://",
	"trusttunnel": "trusttunnel://",
	// tailscale 无标准 URI 格式，仅靠 YAML 配置，不加入映射
}

// 越长的关键字越靠前，防止短前缀错误匹配（如 "ss" 匹配到 "ssr"）
var sortedProtocolKeys = []string{
	"shadowsocks", "trusttunnel", "hysteria2", "wireguard", "juicity",
	"hysteria", "socks5h", "socks4", "socks5", "openvpn", "sudoku",
	"masque", "vless", "vmess", "trojan", "https", "http2", "tuic5",
	"mieru", "anytls", "snell",
	"http", "tuic", "ssr", "ssh", "hy2", "ss", "wg", "hy",
}

// yamlUnmarshalFull 是整体 YAML 解析的唯一入口，测试可替换它计数以观察短路是否生效。
var yamlUnmarshalFull = yaml.Unmarshal

// ParseSubscriptionData 智能分发解析器
func ParseSubscriptionData(data []byte, subURL string) ([]map[string]any, error) {
	nodes, _, err := ParseSubscriptionDataWithCounter(data, subURL, NewFailCounter())
	return nodes, err
}

// ParseSubscriptionDataWithCounter 是 ParseSubscriptionData 的计数器版本：
// 本次调用的行级失败只累加到 fc（调用方每次新建、只认胜出路的计数）。
// 公开旧签名保持不变，内部统一收敛到这里，避免两份分发逻辑漂移。
func ParseSubscriptionDataWithCounter(data []byte, subURL string, fc *FailCounter) ([]map[string]any, int, error) {
	// 优先尝试带注释的 Sing-Box 配置
	if nodes := ParseSingBoxWithMetadataWithCounter(data, fc); len(nodes) > 0 {
		slog.Debug("解析成功", "订阅", stripURLForLog(subURL), "格式", "Sing-Box(Metadata)", "节点", len(nodes))
		return nodes, fc.Load(), nil
	}

	// 尝试 YAML/JSON 结构化解析
	//
	// 含 YAML 别名时禁止整体解析：goccy 会完整展开别名，而别名是横向指数膨胀
	// （385 字节的别名词典可展开出上百万个对象），maxDecodeDepth 只限嵌套深度、
	// 挡不住它。stream.go 的流式主路径已有这道判断，但本函数是非流式兜底路径，
	// 此前没有——含别名的订阅恰恰会落到这里，等于把「内存可控」换回「内存不可控」。
	// 与 stream.go 保持同一口径：命中别名即放弃整体解析。注意行级 YAML 入口
	// 同样拒绝别名（跨行锚点在逐行解析里无法展开），因此含别名的订阅会被
	// 整份丢弃——这是防别名炸弹的有意取舍，不是无损兜底。
	var generic any
	// yamlErr 记住整体解析的错误：所有解析器都未命中时把它附到返回错误里，
	// 用于区分「不是订阅格式」与「是 YAML 但语法损坏」。只在失败路径使用。
	var yamlErr error
	// 体积判定放在别名扫描之前：超限数据本来就不会整体解析，
	// 先扫一遍别名字节没有意义（行级入口各自另有别名防护，见 convert.go）。
	if len(data) > fullParseMaxBytes {
		// 与 convert.go / stream.go 同口径：超大正文不做整份 unmarshal，
		// 否则分块防护之前先来一次 100~150 倍放大。
		slog.Warn("订阅体积超过整份解析上限，跳过整体解析", "订阅", stripURLForLog(subURL), "size", len(data))
	} else if hasYamlAlias(data) {
		slog.Warn("订阅含 YAML 别名，跳过整体解析以防内存放大", "订阅", stripURLForLog(subURL))
	} else if !looksStructured(data) {
		slog.Debug("订阅正文不是结构化配置，跳过整体解析", "订阅", stripURLForLog(subURL))
	} else if err := yamlUnmarshalFull(data, &generic); err != nil {
		yamlErr = err
	} else {
		switch val := generic.(type) {
		case map[string]any:
			// Clash 格式
			if proxies, ok := val["proxies"].([]any); ok {
				nodes := convertListToNodes(proxies)
				slog.Debug("解析成功", "订阅", stripURLForLog(subURL), "格式", "Mihomo/Clash", "节点", len(nodes))
				return nodes, fc.Load(), nil
			}
			// Sing-Box 纯 JSON 格式
			if outbounds, ok := val["outbounds"].([]any); ok {
				nodes := ConvertSingBoxOutboundsWithCounter(outbounds, fc)
				slog.Debug("解析成功", "订阅", stripURLForLog(subURL), "格式", "Sing-Box(JSON)", "节点", len(nodes))
				return nodes, fc.Load(), nil
			}
			// 非标准 JSON (协议名为 Key, e.g. {"vless": [...], "hysteria": [...]})
			if nodes := ConvertProtocolMapWithCounter(val, fc); len(nodes) > 0 {
				slog.Debug("解析成功", "订阅", stripURLForLog(subURL), "格式", "Non-Standard JSON", "数量", len(nodes))
				return nodes, fc.Load(), nil
			} else if hasKnownProtocolKey(val) {
				// 映射分支已消费这份 JSON：不能再落到行级解析，
				// 否则同一个坏链接会被映射与行级各计一次（实测 fc=2）。
				return nil, fc.Load(), fmt.Errorf("未知格式")
			}
		case []any:
			if len(val) == 0 {
				return nil, fc.Load(), nil
			}
			if _, ok := val[0].(string); ok {
				slog.Debug("解析成功", "订阅", stripURLForLog(subURL), "格式", "String List", "节点", len(val))
				strList := make([]string, 0, len(val))
				for _, v := range val {
					if s, ok := v.(string); ok {
						strList = append(strList, s)
					}
				}
				nodes, _ := parseProxyLinksAndConvertC(strList, subURL, fc) // 非流式路径，忽略批次去重数
				return nodes, fc.Load(), nil
			}
			if _, ok := val[0].(map[string]any); ok {
				nodes := ConvertGeneralJSONArrayWithCounter(val, fc)
				slog.Debug("解析成功", "订阅", stripURLForLog(subURL), "格式", "General JSON List", "节点", len(nodes))
				return nodes, fc.Load(), nil
			}
		}
	}

	// ---------------------------------------------------------------
	// 以下均为「行级」格式：同一文件可能同时命中多个解析器
	// （例如：标准 vless:// + 非标准 mihomo 链接混合）
	// 统一收集、去重合并，不再短路返回
	// ---------------------------------------------------------------
	nodes, err := parseLineBasedFormatsC(data, subURL, fc)
	// 所有解析器都未命中：把整体 YAML 解析的错误一并带出，便于区分
	// 「不是订阅」与「是 Clash YAML 但第 N 行语法损坏」。
	// 仅在失败路径附加，且要求数据确有 YAML 结构，避免 base64 / 纯文本
	// 这类常见非 YAML 输入被无意义的 YAML 错误污染。
	if err != nil && yamlErr != nil && looksStructured(data) {
		return nodes, fc.Load(), fmt.Errorf("未知格式: %w", yamlErr)
	}
	return nodes, fc.Load(), err
}

// parseLineBasedFormats 处理所有行级格式，收集全部结果后去重合并
func parseLineBasedFormats(data []byte, subURL string) ([]map[string]any, error) {
	nodes, err := parseLineBasedFormatsC(data, subURL, nil)
	return nodes, err
}

func parseLineBasedFormatsC(data []byte, subURL string, fc *FailCounter) ([]map[string]any, error) {
	seen := make(map[string]struct{})
	var merged []map[string]any
	v2rayFailed := false

	add := func(nodes []map[string]any, format string) {
		before := len(merged)
		for _, n := range nodes {
			k := utils.GenerateProxyKey(n)
			if _, dup := seen[k]; dup {
				continue
			}
			seen[k] = struct{}{}
			merged = append(merged, n)
		}
		if added := len(merged) - before; added > 0 {
			slog.Debug("行级解析命中", "订阅", stripURLForLog(subURL), "格式", format, "新增", added, "总数", len(merged))
		}
	}

	// ① Base64/V2Ray 标准转换
	//    处理整体 base64 编码的订阅（不能省略，parseRawLines 无法处理 base64 blob）
	v2rayOK := false
	if nodes, err := convert.ConvertsV2Ray(data); err == nil && len(nodes) > 0 {
		// patchXhttpOpts(nodes, data) // 补丁：修复 xhttp 缺失字段
		v2rayOK = true
		add(toNormalizeNodesWithCounter(nodes, fc), "Base64/V2Ray")
		slog.Debug("使用了convert.ConvertsV2Ray ", "长度", len(nodes), "总数", len(merged))
	} else if err != nil {
		// 整份调用失败只在没有任何其它失败来源时补 1 次块级计数；
		// 逐行路径会按坏行数精确计数，避免同一批坏行被计两次。
		v2rayFailed = true
	}

	// ② 逐行解析（含 ConvertsV2RayExtra，处理非标准链接）
	//    与 ① 互补：① 不认识的行，② 的 ConvertsV2RayExtra 可能认识。
	//    skipStd 与 stream.go 同口径：① 已成功转换的标准链接行不再逐行重转，
	//    否则同一行会在两条路各计一次失败（坏端口节点实测 fc=2 而非 1）。
	if nodes, _ := parseRawLinesOptC(data, subURL, v2rayOK, fc); len(nodes) > 0 {
		add(nodes, "Raw Lines")
	}

	// ③ 局部合法的多段 proxies 块
	add(extractAndParseProxiesC(data, fc), "Multipart Proxies")

	// ④ 逐行 YAML flow 格式
	add(parseYamlFlowListC(data, fc), "YAML Flow List")

	// ⑤ Surge/Surfboard
	if bytes.Contains(data, []byte("=")) &&
		(bytes.Contains(data, []byte("[VMess]")) || bytes.Contains(data, []byte(", 20"))) {
		add(ParseSurfboardProxies(data), "Surfboard/Surge")
	}

	// ⑥ xray JSON lines
	add(ParseV2RayJSONLinesWithCounter(data, fc), "V2Ray JSON Lines")

	// ⑦ Bracket KV 格式
	add(ParseBracketKVProxiesWithCounter(data, fc), "Bracket KV")

	if len(merged) > 0 {
		slog.Debug("行级解析完成", "订阅", stripURLForLog(subURL), "总数量", len(merged))
		return merged, nil
	}
	if v2rayFailed && len(merged) == 0 && fc.Load() == 0 {
		addLineFail(fc, 1)
	}

	return nil, fmt.Errorf("未知格式")
}

// parseRawLines 读取纯文本行并交给统一解析器
func parseRawLines(data []byte, subURL string) ([]map[string]any, int) {
	return parseRawLinesOpt(data, subURL, false)
}

// coveredByStdConvert 判断一行是否已被 convert.ConvertsV2Ray(整份数据) 处理过，
// 且在 ParseProxyLinksAndConvert 中也只会走同一个 convert.ConvertsV2Ray：
//
//   - 必须以字母开头、紧跟合法的 scheme:// —— 带前导空白/短横线（"- vless://…"）的行，
//     整体转换认不出来，只有逐行路径会去掉前缀，所以不算；
//   - wireguard/wg/ssr 由专用解析器处理，mieru 由 ConvertsV2RayExtra 处理，
//     hy/hy2 会被 FixupProxyLink 改写头部，这些都不算。
func coveredByStdConvert(raw string) bool {
	if raw == "" {
		return false
	}
	if c := raw[0]; !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') {
		return false
	}
	i := strings.Index(raw, "://")
	if i <= 0 {
		return false
	}
	for j := 0; j < i; j++ {
		c := raw[j]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '+' || c == '-' || c == '.') {
			return false
		}
	}
	switch strings.ToLower(raw[:i]) {
	case "wireguard", "wg", "ssr", "mieru", "hy", "hy2":
		return false
	}
	return true
}

// parseRawLinesOpt 是 parseRawLines 的可选优化版本。
//
// skipStd=true 表示调用方刚刚已对「整份数据」成功执行过 convert.ConvertsV2Ray：
// 其中标准 scheme:// 的行已经转换过了，这里再转换一遍只会产出相同的节点，
// 被调用方的跨解析器去重丢弃，纯属重复劳动（对逐行链接订阅，CPU 与内存开销都翻倍）。
// 因此只保留 ConvertsV2Ray 处理不了的行：无协议头（ip:port、base64 片段）、
// 带前导前缀、wg/ssr/mieru/hy 等非标写法。
func parseRawLinesOpt(data []byte, subURL string, skipStd bool) ([]map[string]any, int) {
	return parseRawLinesOptC(data, subURL, skipStd, nil)
}

func parseRawLinesOptC(data []byte, subURL string, skipStd bool, fc *FailCounter) ([]map[string]any, int) {
	scanner := bufio.NewScanner(bytes.NewReader(data))
	// 放大缓冲区：默认上限 bufio.MaxScanTokenSize（64KB），
	// 而 base64 编码的订阅常常是「一整行几百 KB」，用默认值会直接
	// ErrTooLong 中断，整份内容一个节点都提取不出来。
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	var lines []string
	for scanner.Scan() {
		raw := scanner.Text()
		if skipStd && coveredByStdConvert(raw) {
			continue
		}
		line := strings.TrimSpace(raw)
		if line != "" && !strings.HasPrefix(line, "#") {
			lines = append(lines, strings.TrimLeft(line, "- "))
		}
	}
	if err := scanner.Err(); err != nil {
		addLineFail(fc, 1)
		slog.Warn("逐行链接扫描提前结束", "err", err, "已收集行", len(lines))
	}
	if len(lines) == 0 {
		return nil, 0
	}
	return parseProxyLinksAndConvertC(lines, subURL, fc)
}

// FallbackExtractV2Ray 正则提取兜底
func FallbackExtractV2Ray(data []byte, subURL string) []map[string]any {
	decodedData := TryDecodeBase64(data)
	// 解码正文含节点凭据，只记字节数，不记正文。
	slog.Debug("base64解码", "bytes", len(decodedData))
	links := ExtractV2RayLinks(decodedData)
	if len(links) == 0 {
		return nil
	}
	slog.Debug("正则提取链接", "数量", len(links), "URL", stripURLForLog(subURL))
	nodes, _ := ParseProxyLinksAndConvert(links, subURL) // ← 兜底路径，忽略去重数
	return nodes
}

// ExtractClashProviderURLs 从 Clash/Mihomo 配置中提取 proxy-providers 的 url
func ExtractClashProviderURLs(m map[string]any) []string {
	if len(m) == 0 {
		return nil
	}
	keys := []string{"proxy-providers", "proxy_providers", "proxyproviders"}
	out := make([]string, 0, 8)
	for _, k := range keys {
		v, ok := m[k]
		if !ok || v == nil {
			continue
		}
		providers, ok := v.(map[string]any)
		if !ok {
			continue
		}
		for _, prov := range providers {
			pm, ok := prov.(map[string]any)
			if !ok {
				continue
			}
			if u, ok := pm["url"].(string); ok {
				u = strings.TrimSpace(u)
				// -> 增加 DoH / DNS 过滤逻辑 <-
				if u != "" && !IsIgnoredURL(u) {
					out = append(out, u)
				}
			}
		}
	}
	return out
}
