package script

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/dop251/goja"
	"github.com/goccy/go-yaml"

	"github.com/Wenaixi/submatrix/converter/model"
	"github.com/Wenaixi/submatrix/converter/parser"
	"github.com/Wenaixi/submatrix/converter/producer"
)

// proxyUtils 构造注入脚本环境的 ProxyUtils 对象。
//
// 官方 ProxyUtils 有二十多个成员，这里只实现真实脚本里最常用的几个：
//
//	yaml（解析/序列化）、getFlag / removeFlag（旗帜处理）、
//	parse（解析节点）、produce（输出节点）、download（拉取文本）、
//	isIPv4 / isIPv6 / isIP（地址判断）。
//
// 其余成员（MMDB / Gist / age / doh / downloadFile 等）属 P3 范围。
// 未实现的成员在调用时返回 undefined，脚本侧可用 typeof 判断。
//
// rt 参数是必需的：yaml.safeLoad 返回的对象必须构造成真正的 JS 对象，
// 否则 goja 把 Go 的 map 包成只读视图，脚本里 push/unshift 会静默失效。
func proxyUtils(rt *goja.Runtime) map[string]any {
	parse := func(s string) goja.Value { return yamlParseNative(rt, s) }
	return map[string]any{
		"yaml": map[string]any{
			"parse":     parse,
			"safeLoad":  parse,
			"stringify": yamlStringify,
			"safeDump":  yamlStringify,
		},
		"getFlag":    getFlag,
		"removeFlag": removeFlag,
		"parse":      utilsParse,
		"produce":    utilsProduce,
		"download":   utilsDownload,
		"isIPv4":  isIPv4,
		"isIPv6":  isIPv6,
		"isIP":    isIP,
	}
}

// isIPv4/isIPv6/isIP 统一走 net.ParseIP：旧实现按 "."/":" 计数会把
// "host:port"、"http://x" 误判 IPv6、"..." 误判 IPv4，脚本据此决定
// 要不要做域名解析，判错直接改变脚本行为（saveconv-7，潜伏P2）。
func isIPv4(s string) bool {
	ip := net.ParseIP(s)
	return ip != nil && ip.To4() != nil
}

func isIPv6(s string) bool {
	ip := net.ParseIP(s)
	return ip != nil && ip.To4() == nil
}

func isIP(s string) bool { return net.ParseIP(s) != nil }

// yamlParseNative 解析 YAML 并在给定 runtime 里构造真正的 JS 对象。
//
// 返回 goja.Value 而不是 Go 结构，是因为只有 Runtime 构造出来的
// 对象/数组才可写。Go 结构交给 goja 会变成只读视图。
// 解析失败时返回 JS 的 null，与官方 safeLoad 的容错语义一致。
func yamlParseNative(rt *goja.Runtime, s string) goja.Value {
	parsed := yamlParse(s)
	if parsed == nil {
		return goja.Null()
	}
	b, err := json.Marshal(parsed)
	if err != nil {
		return goja.Null()
	}
	v, err := rt.RunString("JSON.parse(" + strconv.Quote(string(b)) + ")")
	if err != nil {
		return goja.Null()
	}
	return v
}

// yamlParse 把 YAML 文本解析成 Go 结构（供内部与序列化用）。
func yamlParse(s string) any {
	var out any
	if err := yaml.Unmarshal([]byte(s), &out); err != nil {
		return nil
	}
	return normalizeYAML(out)
}

// yamlStringify 把对象序列化成 YAML 文本。
func yamlStringify(v any) string {
	b, err := yaml.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
}

// normalizeYAML 把 yaml.v3 解出的嵌套结构统一成 map[string]any / []any，
// 否则脚本里访问中文键或数字键会拿到 map[any]any 而报错。
func normalizeYAML(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = normalizeYAML(val)
		}
		return out
	case map[any]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[fmt.Sprint(k)] = normalizeYAML(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = normalizeYAML(val)
		}
		return out
	default:
		return v
	}
}

// getFlag 从节点名里提取旗帜 emoji，没有则返回空串。
func getFlag(name string) string {
	var b strings.Builder
	for _, r := range name {
		if isFlagRune(r) {
			b.WriteRune(r)
		} else if b.Len() > 0 {
			break
		}
	}
	return b.String()
}

// isFlagRune 判断是否是区域指示符（国旗字母）。
func isFlagRune(r rune) bool {
	return r >= 0x1F1E6 && r <= 0x1F1FF
}

// removeFlag 去掉节点名里的旗帜。
func removeFlag(name string) string {
	var b strings.Builder
	for _, r := range name {
		if isFlagRune(r) || r == 0xFE0F || r == 0x200D {
			continue
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

// utilsParse 解析节点文本，返回节点数组。
func utilsParse(s string) []any {
	ps, err := parser.Parse(s)
	if err != nil {
		return nil
	}
	out := make([]any, 0, len(ps))
	for _, p := range ps {
		out = append(out, p.ToMap())
	}
	return out
}

// utilsProduce 按目标平台输出节点文本。
func utilsProduce(proxies []any, target string) string {
	var ps []model.Proxy
	for _, item := range proxies {
		if m, ok := item.(map[string]any); ok {
			ps = append(ps, model.Normalize(m))
		}
	}
	out, err := producer.Produce(ps, target, producer.Options{
		DeleteUnderscoreFields: true,
	})
	if err != nil {
		return ""
	}
	return string(out)
}

// utilsDownload 拉取远程文本，供脚本获取外部数据。
//
// 设置了超时，避免脚本因网络问题卡死。
// 拨号点带私网守卫（与 proxy/check 的 guardDialer 同一思路）：
// 脚本内容来自订阅配置，不能让脚本把请求打到本机/内网做 SSRF。
func utilsDownload(raw string) string {
	u, err := neturlParse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	client := &http.Client{
		Timeout:   15 * time.Second,
		Transport: &http.Transport{DialContext: guardedScriptDial},
	}
	req, err := http.NewRequest(http.MethodGet, raw, nil)
	if err != nil {
		return ""
	}
	resp, err := client.Do(req)
	if err != nil {
		return ""
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 10<<20)) // 最多 10MB
	if err != nil {
		return ""
	}
	return string(b)
}

// guardedScriptDial 在真正建立连接前拿到已解析的 IP，拒绝本机/内网/链路本地地址。
// 校验与连接使用同一份解析结果，DNS rebinding 没有时间窗口。
func guardedScriptDial(ctx context.Context, network, address string) (net.Conn, error) {
	d := &net.Dialer{
		Timeout: 10 * time.Second,
		Control: func(_, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return err
			}
			ip := net.ParseIP(host)
			if ip == nil {
				return fmt.Errorf("拒绝拨号：无法确认目标地址 %s", address)
			}
			if isForbiddenScriptTarget(ip) {
				return fmt.Errorf("拒绝连接到本机/内网地址: %s", ip)
			}
			return nil
		},
	}
	return d.DialContext(ctx, network, address)
}

// isForbiddenScriptTarget 与 check/dialguard.go、proxy 的 guardDialer 同一口径：
// 回环、私网、未指定、链路本地（单播与组播）都拒绝。
func isForbiddenScriptTarget(ip net.IP) bool {
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast()
}

// neturlParse 仅供 scheme 校验，单独成函数避免与参数名 url 遮蔽混淆。
func neturlParse(raw string) (*url.URL, error) { return url.Parse(raw) }
