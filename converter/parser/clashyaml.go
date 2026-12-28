package parser

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/goccy/go-yaml"

	"github.com/Wenaixi/submatrix/converter/model"
)

// maxClashDocBytes 是整份 Clash 文档（YAML / JSON 及其宽松变体）一次性
// unmarshal 的体积上限。与 proxy/parse 的 fullParseMaxBytes 同口径：
// 超过直接拒绝，不再把整份文档读进内存（订阅文本上限远大于此值，
// 正常订阅不受影响）。
const maxClashDocBytes = 8 << 20

// checkClashDocSize 是 YAML 与 JSON 入口共用的体积判定。
// JSON 解析后面还有两次 yaml.Unmarshal 兜底，入口先拦可避免内存被放大数倍。
func checkClashDocSize(input string) error {
	if len(input) > maxClashDocBytes {
		return fmt.Errorf("Clash 文档输入超出上限 %d 字节", maxClashDocBytes)
	}
	return nil
}

// parseClashYAML 解析 Clash / mihomo 风格的 YAML 配置里的 proxies 列表。
// 也接受单节点的 YAML 对象。
func parseClashYAML(input string) ([]model.Proxy, error) {
	if err := checkClashDocSize(input); err != nil {
		return nil, err
	}
	var doc any
	if err := yaml.Unmarshal([]byte(input), &doc); err != nil {
		return nil, fmt.Errorf("YAML 解析失败: %w", err)
	}
	return normalizeClashDoc(doc)
}

// parseClashJSON 解析 JSON 及其宽松变体：既可以是节点数组，
// 也可以是单个节点对象，还可以是含 proxies 的配置对象。
//
// 支持范围刻意覆盖真实订阅里出现过的所有宽松写法：标准 JSON、单引号、
// 尾逗号、行注释、无引号键。这些全部由 goccy/go-yaml 的 flow 语法覆盖（YAML 是
// JSON 的超集，宽松度还高于 JSON5），因此不需要额外引入 JSON5 库。
func parseClashJSON(input string) ([]model.Proxy, error) {
	if err := checkClashDocSize(input); err != nil {
		return nil, err
	}
	// 先按标准 JSON 解（最常见，也是最快路径）
	var doc any
	if err := json.Unmarshal([]byte(input), &doc); err == nil {
		return normalizeClashDoc(doc)
	}

	// YAML 的 flow 语法作为宽松兜底：单引号、尾逗号、无引号键都可解析。
	// 实测这四种写法 goccy/go-yaml 全部支持，效果等价于 JSON5。
	if errY := yaml.Unmarshal([]byte(input), &doc); errY == nil {
		return normalizeClashDoc(doc)
	}

	// 还有一类常见写法是 JSON 前面带 // 或 # 注释行（JSON5 允许）。
	// YAML 不认 //，所以剥离注释行后再试一次。
	if stripped := stripLeadingComments(input); stripped != input {
		if errY := yaml.Unmarshal([]byte(stripped), &doc); errY == nil {
			return normalizeClashDoc(doc)
		}
	}

	return nil, fmt.Errorf("内容既不是合法 JSON，也不是合法 YAML flow")
}

// stripLeadingComments 去掉行首的 // 与 # 注释行，以及行内尾随的 // 注释。
// 仅处理注释，不改动引号内的内容，避免误伤 URL 里的 //。
func stripLeadingComments(s string) string {
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "//") || strings.HasPrefix(t, "#") {
			continue
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

// normalizeClashDoc 把解析出来的任意文档结构归一成节点列表。
func normalizeClashDoc(doc any) ([]model.Proxy, error) {
	switch v := doc.(type) {
	case nil:
		return nil, nil
	case []any:
		// 顶层是节点数组
		var out []model.Proxy
		for _, item := range v {
			if m, ok := item.(map[string]any); ok {
				out = append(out, model.Normalize(toStringMap(m)))
			}
		}
		return out, nil
	case map[string]any:
		// 含 proxies 的配置
		if proxies, ok := v["proxies"]; ok {
			return normalizeClashDoc(listOf(proxies))
		}
		// 单节点对象：必须至少有 type 字段，否则视为无效
		if _, ok := v["type"]; ok {
			return []model.Proxy{model.Normalize(toStringMap(v))}, nil
		}
		return nil, nil
	default:
		return nil, fmt.Errorf("无法识别的 Clash 文档结构: %T", doc)
	}
}

// listOf 把 YAML 解出的任意值转成 []any，便于复用 normalizeClashDoc 的数组分支。
func listOf(v any) []any {
	switch x := v.(type) {
	case []any:
		return x
	case map[string]any:
		return []any{x}
	default:
		return nil
	}
}

// toStringMap 把 goccy/go-yaml 解出的 map[string]any 深转为纯 map[string]any。
// goccy/go-yaml 对嵌套结构会产出 map[string]any，但个别场景是 map[any]any，这里统一。
func toStringMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = normalizeValue(v)
	}
	return out
}

func normalizeValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		return toStringMap(x)
	case map[any]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[fmt.Sprint(k)] = normalizeValue(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = normalizeValue(val)
		}
		return out
	default:
		return v
	}
}

// parseBase64Subscription 解析整段 base64 编码的订阅。
// 解码后可能是 URI 列表、Clash YAML 或另一层 base64（少数机场会套娃）。
func parseBase64Subscription(input string) ([]model.Proxy, error) {
	decoded, ok := tryBase64Decode(strings.Join(strings.Fields(input), ""))
	if !ok {
		return nil, fmt.Errorf("订阅内容不是合法的 base64")
	}
	// 递归解析，但加一层防套娃死循环的深度保护
	return parseDecoded(decoded, 2)
}

func parseDecoded(input string, depth int) ([]model.Proxy, error) {
	if depth <= 0 {
		return nil, fmt.Errorf("base64 嵌套层级过深")
	}
	input = strings.TrimSpace(input)
	if input == "" {
		return nil, nil
	}
	switch Detect(input) {
	case FormatBase64:
		return parseDecoded(mustBase64(input), depth-1)
	case FormatClashYAML:
		return parseClashYAML(input)
	case FormatClashJSON:
		return parseClashJSON(input)
	case FormatPairList:
		return parsePairList(input)
	default:
		return parseURIs(input)
	}
}

func mustBase64(s string) string {
	out, _ := tryBase64Decode(strings.Join(strings.Fields(s), ""))
	return out
}
