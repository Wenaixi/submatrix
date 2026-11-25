// Package parser 负责把各种订阅输入格式解析成规范化节点。
//
// 支持范围（P0）：节点 URI（ss / ssr / vmess / vless / trojan / hysteria2 / tuic / anytls）、
// Clash(mihomo) YAML、Clash Proxy JSON/JSON5、Loon / Surge / QX 行式格式、Base64 订阅、
// Plain JSON 节点数组。
//
// 设计原则：输入格式识别与解析分派集中在本文件；各格式的细节实现拆到独立文件，
// 便于逐格式与官方实现对照。
package parser

import (
	"strings"

	"github.com/Wenaixi/submatrix/converter/model"
)

// Format 表示识别出的输入格式。
type Format int

const (
	FormatUnknown Format = iota
	// FormatURI 是逐行的节点 URI 列表。
	FormatURI
	// FormatClashYAML 是含 proxies 字段的 Clash/mihomo 配置。
	FormatClashYAML
	// FormatClashJSON 是单个节点对象或节点数组的 JSON/JSON5。
	FormatClashJSON
	// FormatPairList 是 Loon / Surge / QX 的行式 key=value 格式。
	FormatPairList
	// FormatBase64 是整段 base64 编码的订阅内容。
	FormatBase64
)

func (f Format) String() string {
	switch f {
	case FormatURI:
		return "URI"
	case FormatClashYAML:
		return "ClashYAML"
	case FormatClashJSON:
		return "ClashJSON"
	case FormatPairList:
		return "PairList"
	case FormatBase64:
		return "Base64"
	default:
		return "Unknown"
	}
}

// Parse 解析任意受支持的输入，返回规范化节点列表。
// 输入为空时返回空列表且不报错（订阅源偶发空响应属于正常情况）。
func Parse(input string) ([]model.Proxy, error) {
	input = strings.TrimSpace(input)
	if input == "" {
		return nil, nil
	}

	switch Detect(input) {
	case FormatClashYAML:
		return parseClashYAML(input)
	case FormatClashJSON:
		return parseClashJSON(input)
	case FormatBase64:
		return parseBase64Subscription(input)
	case FormatPairList:
		return parsePairList(input)
	case FormatURI:
		return parseURIs(input)
	default:
		// 识别不出来时尝试 URI 逐行解析，很多订阅混着注释与空行，
		// 整段拒绝会让整条链路失败。解析不出节点就返回空列表。
		return parseURIs(input)
	}
}

// Detect 判断输入的格式。判断顺序按"特征强度"从上到下，避免误判。
func Detect(input string) Format {
	input = strings.TrimSpace(input)
	if input == "" {
		return FormatUnknown
	}

	first := firstMeaningfulLine(input)

	// Clash 配置：出现顶层 proxies: 字段
	if strings.HasPrefix(first, "proxies:") || strings.Contains(input, "\nproxies:") {
		return FormatClashYAML
	}
	// 单行 proxies: 也认
	if first == "proxies:" {
		return FormatClashYAML
	}

	// JSON / JSON5：以 { 或 [ 开头
	if strings.HasPrefix(first, "{") || strings.HasPrefix(first, "[") {
		return FormatClashJSON
	}

	// URI 列表：含 ://
	if strings.Contains(first, "://") {
		return FormatURI
	}

	// 行式格式：形如 "name = type, host, port"
	if looksLikePairLine(first) {
		return FormatPairList
	}

	// Base64：去掉空白后可解码，且解码结果含 ://
	if decoded, ok := tryBase64Decode(input); ok && strings.Contains(decoded, "://") {
		return FormatBase64
	}

	return FormatUnknown
}

func firstMeaningfulLine(input string) string {
	for _, line := range strings.Split(input, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "//") {
			continue
		}
		return line
	}
	return ""
}
